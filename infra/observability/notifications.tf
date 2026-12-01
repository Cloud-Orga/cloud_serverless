# notifications.tf

# Un canal de notification e-mail par adresse de `alert_emails` : c'est là qu'arrivent les alertes. Liste vide : les
# alertes existent mais n'envoient rien.
resource "google_monitoring_notification_channel" "email" {
  for_each = toset(var.alert_emails)

  display_name = "Alertes : ${each.value}"
  type         = "email"
  labels = {
    email_address = each.value
  }

  depends_on = [google_project_service.monitoring]
}
