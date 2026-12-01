# Garde la gateway éveillée.
#
# Constat mesuré : API Gateway n'a pas d'instance minimale. Après ~40 minutes sans appel, le premier appel attend
# ~3 s (contre 0,1 s ensuite), ce qui dépasse le délai de Discord et affiche « L'application ne répond plus ».
# La gateway reste le point d'entrée de tout le trafic (règle du sujet) : on la réchauffe au lieu de la contourner.
#
# Une requête GET /discord toutes les 5 minutes (sans clé, sans donnée, sans effet : le proxy répond 200 fixe).
# Limite connue : ça garde une instance éveillée, pas toutes. Coût : quelques centimes par mois.

# Le job Cloud Scheduler `gateway-warmer` : appelle GET /discord par la gateway à la fréquence de `warmer_schedule`,
# pour qu'elle ne s'endorme pas (voir l'explication ci-dessus).
resource "google_cloud_scheduler_job" "gateway_warmer" {
  name             = "gateway-warmer"
  description      = "Réchauffe la gateway pour éviter le démarrage à froid du premier /draw"
  schedule         = var.warmer_schedule
  time_zone        = "Etc/UTC"
  region           = var.region
  attempt_deadline = "30s"

  http_target {
    http_method = "GET"
    uri         = "https://${google_api_gateway_gateway.pixel.default_hostname}/discord"
  }

  # pas de réessai : la prochaine sonde passe dans 5 minutes
  retry_config {
    retry_count = 0
  }

  depends_on = [google_project_service.cloudscheduler]
}
