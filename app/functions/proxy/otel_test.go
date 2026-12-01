package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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

func traceur(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	old := tracer
	tracer = tp.Tracer("test")
	t.Cleanup(func() { tracer = old })
	return rec
}

func mesures(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	r := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))
	old := inst
	inst = newInstruments(mp.Meter("test"))
	t.Cleanup(func() { inst = old })
	return r
}

func compteurs(t *testing.T, r *sdkmetric.ManualReader, name, label string) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				if v, ok := dp.Attributes.Value(attribute.Key(label)); ok {
					out[v.AsString()] += dp.Value
				}
			}
		}
	}
	return out
}

// --- la trace est transmise au worker par les attributs du message --------------------------------------------

func TestLaPublicationEcritLeContexteDeTraceDansLeMessage(t *testing.T) {
	rec := traceur(t)
	ctx, parent := tracer.Start(context.Background(), "requête")
	_, span, attrs := startPublishSpan(ctx, "pixel-events", map[string]string{"correlation_id": "c1"})
	span.End()
	parent.End()

	if attrs["traceparent"] == "" {
		t.Fatal("le message doit porter traceparent")
	}
	if attrs["correlation_id"] != "c1" {
		t.Error("les attributs existants doivent être conservés")
	}
	// ce que fait le worker : il relit les attributs
	got := trace.SpanContextFromContext(propagation.TraceContext{}.Extract(context.Background(), propagation.MapCarrier(attrs)))
	if !got.IsValid() || got.TraceID() != parent.SpanContext().TraceID() {
		t.Errorf("le worker retrouve la trace %s, celle de la requête est %s", got.TraceID(), parent.SpanContext().TraceID())
	}
	if got.SpanID() != span.SpanContext().SpanID() {
		t.Errorf("le worker doit se rattacher au span de publication (%s), pas à %s", span.SpanContext().SpanID(), got.SpanID())
	}
	var kind trace.SpanKind
	for _, s := range rec.Ended() {
		if s.Name() == "pixel-events publish" {
			kind = s.SpanKind()
		}
	}
	if kind != trace.SpanKindProducer {
		t.Errorf("type du span de publication : %v", kind)
	}
}

func TestUnMessageSansAttributsEnRecoitQuandMeme(t *testing.T) {
	traceur(t)
	_, span, attrs := startPublishSpan(context.Background(), "discord-command", nil)
	span.End()
	if attrs["traceparent"] == "" {
		t.Error("même sans attributs de départ, le contexte de trace doit être écrit")
	}
}

func TestLaPublicationDUnePanneEstMarqueeDansLaTrace(t *testing.T) {
	rec := traceur(t)
	_, span, _ := startPublishSpan(context.Background(), "pixel-events", nil)
	span.RecordError(errors.New("pubsub indisponible"))
	span.End()
	if len(rec.Ended()[0].Events()) == 0 {
		t.Error("l'erreur doit figurer dans la trace")
	}
}

// --- le gestionnaire HTTP --------------------------------------------------------------------------------------

func TestLEnveloppeNeChangePasLaReponse(t *testing.T) {
	h := instrumented("test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test", "ok")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("corps"))
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/draw", strings.NewReader("{}")))
	if rec.Code != http.StatusAccepted || rec.Body.String() != "corps" || rec.Header().Get("X-Test") != "ok" {
		t.Errorf("la réponse du gestionnaire doit rester intacte : %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
}

// --- les journaux ---------------------------------------------------------------------------------------------

func TestLesJournauxDuProxyPortentLIdentifiantDeTrace(t *testing.T) {
	t.Setenv("GCP_PROJECT", "mon-projet")
	rec := traceur(t)
	ctx, span := tracer.Start(context.Background(), "requête")
	var buf bytes.Buffer
	l := slog.New(traceHandler{slog.NewJSONHandler(&buf, nil)})
	l.InfoContext(ctx, "pixel envoyé", "correlation_id", "c1")
	span.End()

	var line map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &line); err != nil {
		t.Fatalf("%v : %s", err, buf.String())
	}
	want := "projects/mon-projet/traces/" + rec.Ended()[0].SpanContext().TraceID().String()
	if line["logging.googleapis.com/trace"] != want || line["correlation_id"] != "c1" {
		t.Errorf("journal : %v", line)
	}
}

// --- le cache d'identité : combien d'appels à Discord sont évités --------------------------------------------

func TestLesMesuresDuCacheMontrentLesAppelsEvites(t *testing.T) {
	calls := serveurDiscord(t, 0, 0)
	r := mesures(t)
	for i := 0; i < 50; i++ {
		if _, err := discordIdentity(context.Background(), "tok-A"); err != nil {
			t.Fatal(err)
		}
	}
	got := compteurs(t, r, "auth.cache", "result")
	if got[authMiss] != 1 || got[authHit] != 49 {
		t.Errorf("mesures du cache : %v, attendu 1 appel et 49 évités", got)
	}
	if n := atomic.LoadInt32(calls); n != 1 {
		t.Errorf("%d appels à Discord, 1 attendu", n)
	}
}

func TestLesMesuresDistinguentUnJetonRefuseEtUneRequeteQuiAttend(t *testing.T) {
	serveurDiscord(t, 80*time.Millisecond, 0)
	r := mesures(t)
	for i := 0; i < 3; i++ {
		discordIdentity(context.Background(), "mauvais-1")
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); discordIdentity(context.Background(), "tok-B") }()
	}
	wg.Wait()
	got := compteurs(t, r, "auth.cache", "result")
	if got[authRefused] != 2 {
		t.Errorf("un jeton refusé servi par le cache : %d, 2 attendus (%v)", got[authRefused], got)
	}
	if got[authCoalesced] < 1 || got[authMiss] != 2 {
		t.Errorf("requêtes simultanées : %v (2 appels réels attendus, au moins une requête qui attend)", got)
	}
}

// --- configuration ---------------------------------------------------------------------------------------------

func TestLaTelemetrieDuProxyEstDesactiveeSansProjet(t *testing.T) {
	t.Setenv("GCP_PROJECT", "")
	if telemetryEnabled() {
		t.Error("sans GCP_PROJECT, rien ne doit être exporté")
	}
	if err := setupTelemetry(context.Background())(context.Background()); err != nil {
		t.Error(err)
	}
	t.Setenv("GCP_PROJECT", "p")
	t.Setenv("OTEL_ENABLED", "false")
	if telemetryEnabled() {
		t.Error("OTEL_ENABLED=false doit tout désactiver")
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
