package drawpixel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// --- aides --------------------------------------------------------------------------------------------------

// traceur remplace le traceur du paquet par un traceur qui enregistre ses spans.
func traceur(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	old := tracer
	tracer = tp.Tracer("test")
	t.Cleanup(func() { tracer = old })
	return rec
}

// mesures remplace les instruments du paquet par des instruments lus par le test.
func mesures(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	r := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))
	old := inst
	inst = newInstruments(mp.Meter("test"))
	t.Cleanup(func() { inst = old })
	return r
}

func lire(t *testing.T, r *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]metricdata.Metrics{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

func compte(t *testing.T, m metricdata.Metrics, outcome string) int64 {
	t.Helper()
	sum, ok := m.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("%s n'est pas un compteur", m.Name)
	}
	for _, dp := range sum.DataPoints {
		if v, ok := dp.Attributes.Value(attribute.Key("outcome")); ok && v.AsString() == outcome {
			return dp.Value
		}
	}
	return 0
}

// message construit une requête push ; attrs sont les attributs du message Pub/Sub.
func message(t *testing.T, attrs map[string]string, evt map[string]any) *http.Request {
	t.Helper()
	data, _ := json.Marshal(evt)
	body, _ := json.Marshal(map[string]any{"message": map[string]any{
		"data": data, "messageId": "m1", "attributes": attrs, "publishTime": time.Now().Add(-2 * time.Second),
	}})
	return httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
}

var evtValide = map[string]any{"x": 5, "y": 6, "color": 1, "user_id": "u1"}

func palette1(t *testing.T) {
	t.Helper()
	t.Setenv("PALETTE_JSON", `{"colors":[{"id":1,"name":"blanc"}]}`) // restauré à la fin du test
}

// --- la trace traverse Pub/Sub --------------------------------------------------------------------------------

func TestLaTraceDuProxyContinueDansLeWorker(t *testing.T) {
	palette1(t)
	rec := traceur(t)
	remplacerSave(t, nil)

	// ce que fait le proxy : un span producteur, dont le contexte est écrit dans les attributs du message
	pt := sdktrace.NewTracerProvider().Tracer("proxy")
	ctxProxy, spanProxy := pt.Start(context.Background(), "pixel-events publish")
	attrs := map[string]string{"correlation_id": "c1"}
	propagation.TraceContext{}.Inject(ctxProxy, propagation.MapCarrier(attrs))
	if attrs["traceparent"] == "" {
		t.Fatal("le proxy doit écrire traceparent dans les attributs du message")
	}

	rec2 := httptest.NewRecorder()
	handle(rec2, message(t, attrs, evtValide))
	if rec2.Code != http.StatusOK {
		t.Fatalf("code %d", rec2.Code)
	}

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("%d spans enregistrés, 1 attendu", len(spans))
	}
	s := spans[0]
	if s.SpanKind() != trace.SpanKindConsumer {
		t.Errorf("type de span %v, consommateur attendu", s.SpanKind())
	}
	if s.SpanContext().TraceID() != spanProxy.SpanContext().TraceID() {
		t.Errorf("trace du worker %s, celle du proxy est %s : la trace ne traverse pas Pub/Sub",
			s.SpanContext().TraceID(), spanProxy.SpanContext().TraceID())
	}
	if s.Parent().SpanID() != spanProxy.SpanContext().SpanID() {
		t.Errorf("le parent du span du worker est %s, celui du proxy est %s", s.Parent().SpanID(), spanProxy.SpanContext().SpanID())
	}
	attrsSpan := map[string]string{}
	for _, a := range s.Attributes() {
		attrsSpan[string(a.Key)] = a.Value.Emit()
	}
	if attrsSpan["pixel.outcome"] != outcomeWritten || attrsSpan["correlation.id"] != "c1" || attrsSpan["pixel.x"] != "5" {
		t.Errorf("attributs du span : %v", attrsSpan)
	}
}

func TestSansContexteUneNouvelleTraceCommence(t *testing.T) {
	palette1(t)
	rec := traceur(t)
	remplacerSave(t, nil)
	handle(httptest.NewRecorder(), message(t, map[string]string{"correlation_id": "c1"}, evtValide))
	spans := rec.Ended()
	if len(spans) != 1 || !spans[0].SpanContext().TraceID().IsValid() || spans[0].Parent().IsValid() {
		t.Fatalf("une trace sans parent était attendue : %+v", spans)
	}
}

func TestUnContexteIllisibleNeCasseRien(t *testing.T) {
	palette1(t)
	traceur(t)
	remplacerSave(t, nil)
	rec := httptest.NewRecorder()
	handle(rec, message(t, map[string]string{"traceparent": "n'importe quoi"}, evtValide))
	if rec.Code != http.StatusOK {
		t.Errorf("un traceparent invalide ne doit pas faire échouer le traitement : code %d", rec.Code)
	}
}

func TestUneEcritureEnEchecMarqueLeSpan(t *testing.T) {
	palette1(t)
	rec := traceur(t)
	remplacerSave(t, errors.New("firestore indisponible"))
	r := httptest.NewRecorder()
	handle(r, message(t, nil, evtValide))
	if r.Code != http.StatusInternalServerError {
		t.Fatalf("code %d", r.Code)
	}
	s := rec.Ended()[0]
	if s.Status().Code.String() != "Error" || len(s.Events()) == 0 {
		t.Errorf("statut %v, événements %d : l'erreur doit figurer dans la trace", s.Status(), len(s.Events()))
	}
}

// --- les journaux portent l'identifiant de trace ---------------------------------------------------------------

func TestLesJournauxPortentLIdentifiantDeTrace(t *testing.T) {
	palette1(t)
	t.Setenv("GCP_PROJECT", "mon-projet")
	rec := traceur(t)
	remplacerSave(t, nil)

	var buf bytes.Buffer
	old := logger
	logger = slog.New(traceHandler{slog.NewJSONHandler(&buf, nil)})
	defer func() { logger = old }()

	handle(httptest.NewRecorder(), message(t, nil, evtValide))

	var line map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(bytes.Split(buf.Bytes(), []byte("\n"))[0]), &line); err != nil {
		t.Fatalf("journal illisible : %v (%s)", err, buf.String())
	}
	span := rec.Ended()[0]
	want := "projects/mon-projet/traces/" + span.SpanContext().TraceID().String()
	if line["logging.googleapis.com/trace"] != want {
		t.Errorf("trace du journal %v, attendu %s", line["logging.googleapis.com/trace"], want)
	}
	if line["logging.googleapis.com/spanId"] != span.SpanContext().SpanID().String() {
		t.Errorf("span du journal %v", line["logging.googleapis.com/spanId"])
	}
	if line["correlation_id"] != "" && line["correlation_id"] == nil {
		t.Error("le correlation_id doit rester dans le journal")
	}
}

func TestSansSpanLeJournalNAPasDeChampDeTrace(t *testing.T) {
	var buf bytes.Buffer
	l := slog.New(traceHandler{slog.NewJSONHandler(&buf, nil)})
	l.InfoContext(context.Background(), "bonjour")
	if bytes.Contains(buf.Bytes(), []byte("logging.googleapis.com")) {
		t.Errorf("pas de span, pas de champ de trace : %s", buf.String())
	}
}

// --- les mesures -----------------------------------------------------------------------------------------------

func TestLesMesuresCompteChaqueResultat(t *testing.T) {
	palette1(t)
	r := mesures(t)

	remplacerSave(t, nil)
	handle(httptest.NewRecorder(), message(t, nil, evtValide))
	handle(httptest.NewRecorder(), message(t, nil, evtValide))

	remplacerSave(t, errRateLimited)
	handle(httptest.NewRecorder(), message(t, nil, evtValide))

	remplacerSave(t, errors.New("panne"))
	handle(httptest.NewRecorder(), message(t, nil, evtValide))

	handle(httptest.NewRecorder(), message(t, nil, map[string]any{"x": -1, "y": 0, "color": 1, "user_id": "u"}))

	m := lire(t, r)
	for outcome, want := range map[string]int64{outcomeWritten: 2, outcomeRateLimited: 1, outcomeError: 1, outcomeInvalid: 1} {
		if got := compte(t, m["pixel.processed"], outcome); got != want {
			t.Errorf("résultat %s : %d, attendu %d", outcome, got, want)
		}
	}
}

func TestLaLatenceDeFileEstMesureePourLesPixelsEcrits(t *testing.T) {
	palette1(t)
	r := mesures(t)
	remplacerSave(t, nil)
	handle(httptest.NewRecorder(), message(t, nil, evtValide)) // publié il y a 2 s (voir message)
	m := lire(t, r)["pixel.queue_latency"]
	h, ok := m.Data.(metricdata.Histogram[float64])
	if !ok || len(h.DataPoints) != 1 || h.DataPoints[0].Count != 1 {
		t.Fatalf("une mesure de latence était attendue : %+v", m.Data)
	}
	if got := h.DataPoints[0].Sum; got < 1.5 || got > 5 {
		t.Errorf("latence mesurée %.2f s, environ 2 s attendues", got)
	}
}

func TestUnPixelRefuseOuEnEchecNEstPasUneLatenceDeFile(t *testing.T) {
	palette1(t)
	r := mesures(t)
	remplacerSave(t, errRateLimited)
	handle(httptest.NewRecorder(), message(t, nil, evtValide))
	if h, ok := lire(t, r)["pixel.queue_latency"].Data.(metricdata.Histogram[float64]); ok && len(h.DataPoints) > 0 && h.DataPoints[0].Count > 0 {
		t.Error("la latence ne mesure que les pixels écrits")
	}
}

// --- configuration ---------------------------------------------------------------------------------------------

func TestLaTelemetrieEstDesactiveeSansProjet(t *testing.T) {
	t.Setenv("GCP_PROJECT", "")
	if telemetryEnabled() {
		t.Error("sans GCP_PROJECT (tests, local), rien ne doit être exporté")
	}
	if err := setupTelemetry(context.Background())(context.Background()); err != nil {
		t.Errorf("l'arrêt d'une télémétrie désactivée doit réussir : %v", err)
	}
	t.Setenv("GCP_PROJECT", "p")
	t.Setenv("OTEL_ENABLED", "false")
	if telemetryEnabled() {
		t.Error("OTEL_ENABLED=false doit tout désactiver")
	}
}

func TestSamplingRatio(t *testing.T) {
	for in, want := range map[string]float64{"": 1, "abc": 1, "-1": 1, "2": 1, "0": 0, "0.1": 0.1, "1": 1} {
		t.Setenv("OTEL_TRACES_SAMPLER_ARG", in)
		if got := samplingRatio(); got != want {
			t.Errorf("OTEL_TRACES_SAMPLER_ARG=%q -> %v, attendu %v", in, got, want)
		}
	}
}

func TestResourceHasProjectID(t *testing.T) {
	res := newResource(context.Background(), "mon-projet")
	found := map[string]string{}
	for _, kv := range res.Attributes() {
		found[string(kv.Key)] = kv.Value.Emit()
	}
	if found["gcp.project_id"] != "mon-projet" || found["service.name"] == "" {
		t.Fatalf("ressource incomplète : %v", found)
	}
}

// Un pixel publié avant /admin clear est ignoré : la mesure le distingue d'un pixel écrit.
func TestUnPixelAnterieurALEffacementEstCompteApart(t *testing.T) {
	palette1(t)
	r := mesures(t)
	fakeConfig(t, serverConfig{ClearedAt: time.Now().Add(time.Hour)}, nil)
	saved := remplacerSave(t, nil)

	handle(httptest.NewRecorder(), message(t, nil, evtValide))

	m := lire(t, r)
	if saved.calls != 0 || compte(t, m["pixel.processed"], outcomeCleared) != 1 || compte(t, m["pixel.processed"], outcomeWritten) != 0 {
		t.Errorf("écritures=%d, cleared=%d, written=%d ; attendu 0, 1, 0", saved.calls,
			compte(t, m["pixel.processed"], outcomeCleared), compte(t, m["pixel.processed"], outcomeWritten))
	}
}
