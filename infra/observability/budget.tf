# budget.tf

# Alerte de budget : prévient par e-mail quand la dépense du projet approche ou dépasse le montant mensuel prévu.
# Un budget ne coupe rien : il prévient seulement. Le plafond réel du coût reste celui des `max_instances`.
#
# Le budget vit sur le compte de facturation, pas sur le projet : le compte qui applique cette stack doit avoir
# roles/billing.costsManager sur ce compte. dev et prd partagent le même compte : le filtre par projet sépare les deux.

# Le filtre attend le numéro du projet, pas son id
data "google_project" "current" {
  project_id = var.project_id
}

resource "google_billing_budget" "monthly" {
  billing_account = var.billing_account
  display_name    = "Budget mensuel ${var.project_id}"

  budget_filter {
    projects = ["projects/${data.google_project.current.number}"]

    # Coût brut, sans les crédits : sur un compte payé par des crédits, le coût net reste à 0 et l'alerte ne
    # partirait jamais
    credit_types_treatment = "EXCLUDE_ALL_CREDITS"

    # Pas de période donnée : mois calendaire par défaut, la dépense repart de 0 le 1er
  }

  # Sans currency_code, le montant est dans la devise du compte de facturation (une devise différente est refusée)
  amount {
    specified_amount {
      units = tostring(var.monthly_budget)
    }
  }

  # Dépense réelle : premier signal, à regarder, dépassé
  threshold_rules {
    threshold_percent = 0.5
  }
  threshold_rules {
    threshold_percent = 0.9
  }
  threshold_rules {
    threshold_percent = 1.0
  }

  # Dépense prévue : prévient avant la fin du mois si la tendance dépasse le budget
  threshold_rules {
    threshold_percent = 1.0
    spend_basis       = "FORECASTED_SPEND"
  }

  # Mêmes destinataires que les alertes de monitoring (locals.channels, dans alerts.tf). Les administrateurs du
  # compte de facturation reçoivent aussi l'e-mail par défaut de Google.
  all_updates_rule {
    monitoring_notification_channels = local.channels
  }

  depends_on = [google_project_service.monitoring]
}
