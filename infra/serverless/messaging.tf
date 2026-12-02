# messaging.tf

# Active l'API Pub/Sub.
resource "google_project_service" "pubsub" {
  service            = "pubsub.googleapis.com"
  disable_on_destroy = false
}

# Topic `pixel-events` : les pixels à écrire. Publié par les deux proxys, consommé par `draw-pixel`. Garde les
# messages 7 jours.
resource "google_pubsub_topic" "pixel_events" {
  name                       = "pixel-events"
  message_retention_duration = "604800s"

  depends_on = [google_project_service.pubsub]
}

# Topic de la file d'erreurs des pixels : il reçoit un message après 10 tentatives de livraison échouées.
resource "google_pubsub_topic" "pixel_events_dlq" {
  name                       = "pixel-events-dlq"
  message_retention_duration = "604800s"

  depends_on = [google_project_service.pubsub]
}

# Souscription « de garde » sur la file d'erreurs : elle ne sert qu'à garder les messages en échec lisibles (7
# jours), pour les inspecter ou les rejouer.
resource "google_pubsub_subscription" "pixel_events_dlq_hold" {
  name  = "pixel-events-dlq-hold"
  topic = google_pubsub_topic.pixel_events_dlq.id

  message_retention_duration = "604800s"

  expiration_policy {
    ttl = ""
  }
}

# Souscription push de `draw-pixel` sur `pixel-events` : Pub/Sub appelle la fonction avec un jeton OIDC, réessaie
# (de 5 s à 120 s) et envoie en file d'erreurs après 10 échecs. Garde aussi les messages acquittés 7 jours.
resource "google_pubsub_subscription" "pixel_events_worker" {
  name  = "pixel-events-worker"
  topic = google_pubsub_topic.pixel_events.id

  ack_deadline_seconds       = 60
  retain_acked_messages      = true
  message_retention_duration = "604800s"

  # Mesuré (scripts/load_test.py) : quand beaucoup de messages d'un même utilisateur se disputent son document de
  # limite de débit, les transactions échouent par contention et sont réessayées ; avec 5 tentatives, 15 % des pixels
  # tombaient en file d'erreurs. 10 tentatives, avec des réessais plus rapprochés (5 s à 2 minutes, soit environ
  # 10 minutes au total), laissent la contention se résorber avant de renoncer. Ce qui reste en file d'erreurs se
  # rejoue avec scripts/replay_dlq.py.
  retry_policy {
    minimum_backoff = "5s"
    maximum_backoff = "120s"
  }

  dead_letter_policy {
    dead_letter_topic     = google_pubsub_topic.pixel_events_dlq.id
    max_delivery_attempts = 10
  }

  # Push : Pub/Sub appelle le worker avec un jeton OIDC (le statut HTTP vaut acquittement)
  push_config {
    push_endpoint = module.draw_pixel.uri

    oidc_token {
      service_account_email = google_service_account.pubsub_push.email
    }
  }

  expiration_policy {
    ttl = ""
  }

  depends_on = [
    google_cloud_run_v2_service_iam_member.push_invokes_draw_pixel,
    google_service_account_iam_member.pubsub_creates_push_tokens,
  ]
}

# Crée l'identité de service de Pub/Sub dans le projet : c'est elle qui publie dans les files d'erreurs et qui
# fabrique les jetons des appels push.
resource "google_project_service_identity" "pubsub" {
  provider = google-beta
  service  = "pubsub.googleapis.com"

  depends_on = [google_project_service.pubsub]
}

# Autorise Pub/Sub à publier dans la file d'erreurs des pixels (nécessaire à la politique de dead-letter).
resource "google_pubsub_topic_iam_member" "dlq_publisher" {
  topic  = google_pubsub_topic.pixel_events_dlq.id
  role   = "roles/pubsub.publisher"
  member = google_project_service_identity.pubsub.member
}

# Autorise Pub/Sub à acquitter les messages de la souscription du worker (nécessaire pour les renvoyer en file
# d'erreurs).
resource "google_pubsub_subscription_iam_member" "worker_subscriber" {
  subscription = google_pubsub_subscription.pixel_events_worker.id
  role         = "roles/pubsub.subscriber"
  member       = google_project_service_identity.pubsub.member
}

# Topic `discord-command` : les commandes Discord lentes (/admin, /get, /snapshot), avec le nom de la commande en
# attribut. Publié par `discord-proxy`.
resource "google_pubsub_topic" "discord_command" {
  name                       = "discord-command"
  message_retention_duration = "604800s"

  depends_on = [google_project_service.pubsub]
}

# Topic de la file d'erreurs des commandes Discord : il reçoit un message après 5 tentatives échouées.
resource "google_pubsub_topic" "discord_command_dlq" {
  name                       = "discord-command-dlq"
  message_retention_duration = "604800s"

  depends_on = [google_project_service.pubsub]
}

# Souscription de garde de la file d'erreurs des commandes : elle garde les messages lisibles à la main (une
# commande Discord n'est jamais rejouée).
resource "google_pubsub_subscription" "discord_command_dlq_hold" {
  name  = "discord-command-dlq-hold"
  topic = google_pubsub_topic.discord_command_dlq.id

  message_retention_duration = "604800s"

  expiration_policy {
    ttl = ""
  }
}

# Une souscription par type de commande : le filtre ne laisse passer que command = "admin"
# (un filtre ne se modifie pas après création : le changer recrée la souscription)
resource "google_pubsub_subscription" "discord_command_admin" {
  name  = "discord-command-admin"
  topic = google_pubsub_topic.discord_command.id

  filter = "attributes.command = \"admin\""

  ack_deadline_seconds       = 60
  retain_acked_messages      = true
  message_retention_duration = "604800s"

  retry_policy {
    minimum_backoff = "10s"
    maximum_backoff = "300s"
  }

  dead_letter_policy {
    dead_letter_topic     = google_pubsub_topic.discord_command_dlq.id
    max_delivery_attempts = 5
  }

  # Push : Pub/Sub appelle admin-cmd avec un jeton OIDC (le statut HTTP vaut acquittement)
  push_config {
    push_endpoint = module.admin_cmd.uri

    oidc_token {
      service_account_email = google_service_account.pubsub_push.email
    }
  }

  expiration_policy {
    ttl = ""
  }

  depends_on = [
    google_cloud_run_v2_service_iam_member.push_invokes_admin_cmd,
    google_service_account_iam_member.pubsub_creates_push_tokens,
  ]
}

# Autorise Pub/Sub à publier dans la file d'erreurs des commandes Discord.
resource "google_pubsub_topic_iam_member" "discord_command_dlq_publisher" {
  topic  = google_pubsub_topic.discord_command_dlq.id
  role   = "roles/pubsub.publisher"
  member = google_project_service_identity.pubsub.member
}

# Autorise Pub/Sub à acquitter les messages de la souscription `discord-command-admin`.
resource "google_pubsub_subscription_iam_member" "discord_command_admin_subscriber" {
  subscription = google_pubsub_subscription.discord_command_admin.id
  role         = "roles/pubsub.subscriber"
  member       = google_project_service_identity.pubsub.member
}
