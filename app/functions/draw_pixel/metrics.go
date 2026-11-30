package drawpixel

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Résultats possibles du traitement d'un message (étiquette « outcome »).
const (
	outcomeWritten     = "written"      // pixel écrit
	outcomeRateLimited = "rate_limited" // pixel abandonné par la limite de débit
	outcomeInvalid     = "invalid"      // message refusé (validation)
	outcomeError       = "error"        // échec d'écriture : le message sera réessayé
	outcomeCleared     = "cleared"      // publié avant un /admin clear : ignoré
)

// instruments : les mesures de l'application. Elles s'ajoutent à celles de la plateforme (Cloud Run, Pub/Sub).
type instruments struct {
	processed    metric.Int64Counter     // messages traités, par résultat
	queueLatency metric.Float64Histogram // du moment où le proxy publie jusqu'à l'écriture : la vraie latence d'un pixel
	writeTime    metric.Float64Histogram // durée de l'écriture Firestore seule
	limitReads   metric.Int64Counter     // lectures de la limite de l'utilisateur (le cache les évite)
}

func newInstruments(m metric.Meter) *instruments {
	i := &instruments{}
	i.processed, _ = m.Int64Counter("pixel.processed",
		metric.WithDescription("Messages de pixel traités, par résultat"), metric.WithUnit("{message}"))
	i.queueLatency, _ = m.Float64Histogram("pixel.queue_latency",
		metric.WithDescription("Durée entre la publication du pixel par le proxy et son écriture dans Firestore"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120, 300))
	i.writeTime, _ = m.Float64Histogram("pixel.write_duration",
		metric.WithDescription("Durée de l'écriture d'un pixel dans Firestore"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10))
	i.limitReads, _ = m.Int64Counter("pixel.limit_reads",
		metric.WithDescription("Lectures Firestore de la limite de débit d'un utilisateur (hors cache)"), metric.WithUnit("{read}"))
	return i
}

// inst est remplacé par setupTelemetry (vrai fournisseur) ou par les tests ; par défaut il ne mesure rien d'exporté.
var inst = newInstruments(otel.Meter(instrumentationName))

func (i *instruments) recordProcessed(ctx context.Context, outcome string) {
	i.processed.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

func (i *instruments) recordQueueLatency(ctx context.Context, since time.Time) {
	if since.IsZero() {
		return
	}
	i.queueLatency.Record(ctx, time.Since(since).Seconds())
}
