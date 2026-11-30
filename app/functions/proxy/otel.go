package proxy

// OpenTelemetry : traces et métriques envoyées à Google Cloud (Cloud Trace et Cloud Monitoring) en OTLP,
// directement, sans collecteur à déployer.
//
// Ce fichier est identique dans chaque fonction (au nom du paquet près), comme palette.go : chaque fonction est un
// module Go déployé seul, il n'y a pas de code partagé entre elles.
//
// Désactivé quand GCP_PROJECT est absent (tests, exécution locale) ou OTEL_ENABLED=false : les traceurs et les
// instruments restent alors des objets sans effet, et le code instrumenté s'exécute sans rien exporter.

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/detectors/gcp"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/oauth"
)

const (
	instrumentationName = "cloud_serverless/proxy"
	defaultOTLPEndpoint = "telemetry.googleapis.com:443"
	exportScope         = "https://www.googleapis.com/auth/cloud-platform"
)

// Variables de paquet, remplaçables par les tests (voir otel_test.go).
var (
	tracer     trace.Tracer                  = otel.Tracer(instrumentationName)
	propagator propagation.TextMapPropagator = propagation.TraceContext{}
)

// samplingRatio lit OTEL_TRACES_SAMPLER_ARG (0 à 1) ; absent ou invalide : toutes les traces.
// Le choix d'échantillonnage fait par l'appelant (la fonction qui a publié le message) est respecté : une trace
// commencée dans le proxy et échantillonnée l'est aussi dans le worker.
func samplingRatio() float64 {
	if v, err := strconv.ParseFloat(os.Getenv("OTEL_TRACES_SAMPLER_ARG"), 64); err == nil && v >= 0 && v <= 1 {
		return v
	}
	return 1
}

func telemetryEnabled() bool {
	return os.Getenv("GCP_PROJECT") != "" && os.Getenv("OTEL_ENABLED") != "false"
}

// setupTelemetry configure les exportateurs. Il renvoie la fonction qui envoie ce qui reste en mémoire.
// Une erreur de configuration n'empêche jamais la fonction de démarrer : on perd la télémétrie, pas le service.
func setupTelemetry(ctx context.Context) (shutdown func(context.Context) error) {
	noop := func(context.Context) error { return nil }
	if !telemetryEnabled() {
		return noop
	}
	project := os.Getenv("GCP_PROJECT")
	endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	if endpoint == "" {
		endpoint = defaultOTLPEndpoint
	}

	// authentification : identifiants du compte de service de la fonction, jeton ajouté à chaque appel
	perRPC, err := oauth.NewApplicationDefault(ctx, exportScope)
	if err != nil {
		slog.Warn("télémétrie désactivée : identifiants indisponibles", "error", err.Error())
		return noop
	}
	secure := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	headers := map[string]string{"x-goog-user-project": project}

	res := newResource(ctx, project)

	traceExp, err := otlptracegrpc.New(ctx,
		otlptracegrpc.WithEndpoint(endpoint), otlptracegrpc.WithTLSCredentials(secure),
		otlptracegrpc.WithDialOption(grpc.WithPerRPCCredentials(perRPC)), otlptracegrpc.WithHeaders(headers))
	if err != nil {
		slog.Warn("télémétrie désactivée : exportateur de traces", "error", err.Error())
		return noop
	}
	metricExp, err := otlpmetricgrpc.New(ctx,
		otlpmetricgrpc.WithEndpoint(endpoint), otlpmetricgrpc.WithTLSCredentials(secure),
		otlpmetricgrpc.WithDialOption(grpc.WithPerRPCCredentials(perRPC)), otlpmetricgrpc.WithHeaders(headers))
	if err != nil {
		slog.Warn("télémétrie désactivée : exportateur de métriques", "error", err.Error())
		return noop
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(samplingRatio()))),
		// envoi par lots toutes les 2 s : un envoi par requête coûterait trop cher sous charge
		sdktrace.WithBatcher(traceExp, sdktrace.WithBatchTimeout(2*time.Second)),
	)
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExp, sdkmetric.WithInterval(30*time.Second))),
	)
	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	otel.SetTextMapPropagator(propagator)
	tracer = tp.Tracer(instrumentationName)
	inst = newInstruments(mp.Meter(instrumentationName))

	return func(ctx context.Context) error {
		err1 := tp.Shutdown(ctx)
		err2 := mp.Shutdown(ctx)
		if err1 != nil {
			return err1
		}
		return err2
	}
}

func serviceName() string {
	if v := os.Getenv("K_SERVICE"); v != "" {
		return v
	}
	return "proxy"
}

// La télémétrie est configurée au chargement du paquet, donc avant les init() qui enregistrent les gestionnaires
// HTTP : un gestionnaire enveloppé par otelhttp doit voir les vrais fournisseurs de traces et de mesures.
var shutdownTelemetry = setupTelemetry(context.Background())

// init arrête proprement la télémétrie à l'arrêt demandé par Cloud Run (SIGTERM, 10 s de délai) pour ne pas
// perdre les dernières mesures.
func init() {
	shutdown := shutdownTelemetry
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	go func() {
		<-term
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdown(ctx)
	}()
}

// instrumented enveloppe un gestionnaire HTTP : un span par requête (le début de la trace si l'appelant n'en fournit
// pas), et les mesures HTTP standard (durée, taille, statuts) exportées comme les autres.
func instrumented(operation string, h func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
	return otelhttp.NewHandler(http.HandlerFunc(h), operation).ServeHTTP
}

// newResource décrit le service qui émet. gcp.project_id est EXIGÉ par telemetry.googleapis.com (sans lui, chaque
// envoi est refusé : « Resource is missing required attribute gcp.project_id ») et le détecteur GCP ne le pose pas.
func newResource(ctx context.Context, project string) *resource.Resource {
	attrs := resource.WithAttributes(
		attribute.String("service.name", serviceName()),
		attribute.String("gcp.project_id", project),
	)
	res, err := resource.New(ctx, resource.WithDetectors(gcp.NewDetector()), resource.WithTelemetrySDK(), attrs)
	if res == nil || err != nil && res.Len() == 0 {
		// détection absente : on garde au moins les attributs obligatoires
		res, _ = resource.New(ctx, resource.WithTelemetrySDK(), attrs)
	}
	return res
}
