package proxy

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Résultats du cache d'identité Discord (étiquette « result »).
const (
	authHit       = "hit"       // identité servie par le cache : aucun appel à Discord
	authMiss      = "miss"      // appel à Discord
	authRefused   = "refused"   // jeton refusé, servi par le cache : aucun appel à Discord
	authCoalesced = "coalesced" // requête simultanée qui a attendu l'appel d'une autre
)

// instruments : les mesures du proxy. Les mesures HTTP (durée, taille, statuts) sont produites par otelhttp.
type instruments struct {
	authCache       metric.Int64Counter     // appels au cache d'identité, par résultat : combien d'appels à Discord évités
	publishDuration metric.Float64Histogram // durée de la publication Pub/Sub, par topic
	commands        metric.Int64Counter     // commandes Discord reçues, par commande
}

func newInstruments(m metric.Meter) *instruments {
	i := &instruments{}
	i.authCache, _ = m.Int64Counter("auth.cache",
		metric.WithDescription("Vérifications de l'identité Discord, par résultat du cache"), metric.WithUnit("{request}"))
	i.publishDuration, _ = m.Float64Histogram("pubsub.publish_duration",
		metric.WithDescription("Durée de la publication d'un message Pub/Sub (jusqu'à l'accusé)"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2))
	i.commands, _ = m.Int64Counter("discord.commands",
		metric.WithDescription("Commandes Discord acceptées, par commande"), metric.WithUnit("{command}"))
	return i
}

// inst est remplacé par setupTelemetry (vrai fournisseur) ou par les tests.
var inst = newInstruments(otel.Meter(instrumentationName))

func (i *instruments) recordAuth(ctx context.Context, result string) {
	i.authCache.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}
