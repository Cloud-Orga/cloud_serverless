# main.tf

# Palette commune au back et au front (config/palette.json). Les fonctions la reçoivent en variable
# d'environnement : une seule source de vérité, et changer la palette redéploie les fonctions concernées.
locals {
  palette_json = jsonencode(jsondecode(file("${path.module}/../../config/palette.json")))
}

# Bucket où Terraform dépose le code zippé de chaque fonction ; Cloud Run construit la fonction à partir de là.
resource "google_storage_bucket" "functions_src" {
  name                        = "${var.project_id}-functions-src"
  location                    = var.region
  uniform_bucket_level_access = true
}

# Fonction `discord-proxy` : l'entrée de Discord (POST /discord : signature Ed25519, /draw, réponses différées,
# sonde GET). Même code que `proxy`, autre point d'entrée et autre compte de service.
module "discord_proxy" {
  source               = "./modules/function"
  trace_sampling_ratio = var.trace_sampling_ratio

  project_id    = var.project_id
  region        = var.region
  name          = "discord-proxy"
  entry_point   = "DiscordProxy"
  source_dir    = "${path.module}/../../app/functions/proxy"
  source_bucket = google_storage_bucket.functions_src.name

  env = {
    GCP_PROJECT        = var.project_id
    TOPIC_NAME         = google_pubsub_topic.pixel_events.name
    DISCORD_TOPIC_NAME = google_pubsub_topic.discord_command.name
    PALETTE_JSON       = local.palette_json
  }

  # Clé publique Discord : lue dans Secret Manager, jamais écrite dans le code ni dans le state
  secret_env = {
    DISCORD_PUBLIC_KEY = google_secret_manager_secret.discord_public_key.secret_id
  }

  # Discord impose 3 secondes : une instance reste chaude pour éviter le démarrage à froid (mesuré > 3 s au premier appel)
  min_instances = 1

  # Plafond d'instances : un pic de requêtes (ou un abus) ne peut pas faire exploser le coût
  max_instances = 50

  # Plusieurs commandes simultanées doivent tenir dans l'instance chaude : avec une requête par instance, la
  # deuxième tomberait sur une instance froide et dépasserait les 3 secondes de Discord.
  # Le code est sûr en concurrence (verrous, tests avec le détecteur de course) ; 1 vCPU est le minimum exigé.
  concurrency = 40
  cpu         = "1"
  memory      = "512M"

  # La fonction démarre seulement quand elle a le droit de lire ce secret
  wait_for = concat(
    [google_secret_manager_secret_iam_member.proxy_discord_public_key],
    google_secret_manager_secret_version.discord_public_key[*],
    values(google_project_service.apis),
  )
}

# Fonction `proxy` : l'entrée du web (POST /draw). Elle vérifie le jeton Discord, valide le pixel, le publie sur
# `pixel-events` et répond 202.
module "proxy" {
  source               = "./modules/function"
  trace_sampling_ratio = var.trace_sampling_ratio

  project_id    = var.project_id
  region        = var.region
  name          = "proxy"
  entry_point   = "Proxy"
  source_dir    = "${path.module}/../../app/functions/proxy"
  source_bucket = google_storage_bucket.functions_src.name

  env = {
    GCP_PROJECT = var.project_id
    TOPIC_NAME  = google_pubsub_topic.pixel_events.name

    # Origines des fronts autorisées par CORS (jamais "*")
    ALLOWED_ORIGINS = join(",", var.cors_allowed_origins)

    PALETTE_JSON = local.palette_json
  }

  # Une instance reste chaude : le premier dessin d'un utilisateur ne paie pas un démarrage à froid.
  # Coût : une instance facturée en continu par environnement (comme discord-proxy).
  min_instances = 1

  # Plafond d'instances : la porte d'entrée est celle qui encaisse un pic de requêtes (ou un abus)
  max_instances = 50

  # Un trait de pinceau envoie un pixel par requête : plusieurs requêtes par instance, comme discord-proxy
  concurrency = 40
  cpu         = "1"
  memory      = "512M"

  # les API (Cloud Run, Cloud Functions, Cloud Build) doivent être actives avant la première fonction
  wait_for = values(google_project_service.apis)
}

# Lecture d'un pixel : GET /pixel?x=&y= (lecture seule de Firestore)
module "get_pixel" {
  source               = "./modules/function"
  trace_sampling_ratio = var.trace_sampling_ratio

  project_id    = var.project_id
  region        = var.region
  name          = "get-pixel"
  entry_point   = "GetPixel"
  source_dir    = "${path.module}/../../app/functions/get_pixel"
  source_bucket = google_storage_bucket.functions_src.name

  env = {
    GCP_PROJECT     = var.project_id
    ALLOWED_ORIGINS = join(",", var.cors_allowed_origins)
    PALETTE_JSON    = local.palette_json
  }

  # Lecture d'un document : surtout de l'attente réseau, comme draw-pixel
  concurrency = 40
  cpu         = "1"
  memory      = "512M"

  wait_for   = values(google_project_service.apis)
  depends_on = [google_firestore_database.main]
}

# Les proxys lisent config/state pour refuser les dessins pendant une pause
resource "google_project_iam_member" "proxy_datastore" {
  for_each = {
    proxy         = module.proxy.service_account_member
    discord_proxy = module.discord_proxy.service_account_member
  }
  project = var.project_id
  role    = "roles/datastore.viewer"
  member  = each.value
}

# Lecture seule : cette fonction ne peut rien écrire dans Firestore
resource "google_project_iam_member" "get_pixel_datastore" {
  project = var.project_id
  role    = "roles/datastore.viewer"
  member  = module.get_pixel.service_account_member
}

# Droit de publier sur `pixel-events` pour le compte du `proxy` : c'est la seule chose qu'il peut faire côté
# Pub/Sub.
resource "google_pubsub_topic_iam_member" "proxy_publisher" {
  topic  = google_pubsub_topic.pixel_events.id
  role   = "roles/pubsub.publisher"
  member = module.proxy.service_account_member
}

# Le proxy Discord publie aussi /draw directement sur le topic des pixels (même événement que le web)
resource "google_pubsub_topic_iam_member" "discord_proxy_pixel_publisher" {
  topic  = google_pubsub_topic.pixel_events.id
  role   = "roles/pubsub.publisher"
  member = module.discord_proxy.service_account_member
}

# Le proxy Discord publie les commandes, sur ce topic uniquement
resource "google_pubsub_topic_iam_member" "proxy_discord_publisher" {
  topic  = google_pubsub_topic.discord_command.id
  role   = "roles/pubsub.publisher"
  member = module.discord_proxy.service_account_member
}

# Le proxy Discord peut lire la clé publique Discord, et aucun autre secret
resource "google_secret_manager_secret_iam_member" "proxy_discord_public_key" {
  secret_id = google_secret_manager_secret.discord_public_key.secret_id
  role      = "roles/secretmanager.secretAccessor"
  member    = module.discord_proxy.service_account_member
}

# Identite de la gateway
resource "google_service_account" "gateway" {
  account_id   = "gateway-sa"
  display_name = "Identité de l'API Gateway"
}

# Gateway invoke le proxy
resource "google_cloud_run_v2_service_iam_member" "gateway_invokes_proxy" {
  project  = var.project_id
  location = var.region
  name     = module.proxy.name
  role     = "roles/run.invoker"
  member   = google_service_account.gateway.member
}

# Gateway invoke le proxy Discord
resource "google_cloud_run_v2_service_iam_member" "gateway_invokes_discord_proxy" {
  project  = var.project_id
  location = var.region
  name     = module.discord_proxy.name
  role     = "roles/run.invoker"
  member   = google_service_account.gateway.member
}

# Gateway invoke la lecture d'un pixel
resource "google_cloud_run_v2_service_iam_member" "gateway_invokes_get_pixel" {
  project  = var.project_id
  location = var.region
  name     = module.get_pixel.name
  role     = "roles/run.invoker"
  member   = google_service_account.gateway.member
}

# L'API « pixel-api » de la gateway : le conteneur logique de ses configurations. Son service géré porte la clé
# d'API.
resource "google_api_gateway_api" "pixel" {
  provider = google-beta
  api_id   = "pixel-api"

  depends_on = [google_project_service.apis]
}

# La configuration de l'API : le fichier OpenAPI (routes, clé d'API, fonctions cibles) envoyé à la gateway. Une
# nouvelle configuration remplace l'ancienne (create_before_destroy).
resource "google_api_gateway_api_config" "pixel" {
  provider             = google-beta
  api                  = google_api_gateway_api.pixel.api_id
  api_config_id_prefix = "pixel-config-"

  openapi_documents {
    document {
      path = "pixel-api.yaml"
      contents = base64encode(templatefile("${path.module}/openapi/pixel-api.yaml.tftpl", {
        proxy_url         = module.proxy.uri
        discord_proxy_url = module.discord_proxy.uri
        get_pixel_url     = module.get_pixel.uri
      }))
    }
  }

  gateway_config {
    backend_config {
      google_service_account = google_service_account.gateway.email
    }
  }

  lifecycle {
    create_before_destroy = true
  }
}

# La gateway `pixel-gw` : l'adresse publique (`*.gateway.dev`) qui expose la configuration ci-dessus. C'est le point
# d'entrée de l'API.
resource "google_api_gateway_gateway" "pixel" {
  provider   = google-beta
  gateway_id = "pixel-gw"
  api_config = google_api_gateway_api_config.pixel.id
  region     = var.region
}

# Active le service géré propre à l'API (requis pour qu'une clé puisse le cibler)
resource "google_project_service" "pixel_api" {
  service            = google_api_gateway_api.pixel.managed_service
  disable_on_destroy = false

  # Le service géré n'a pas de configuration tant qu'aucune config d'API n'existe : l'activer avant échoue
  # (403 SERVICE_CONFIG_NOT_FOUND, vu sur un projet neuf). On attend donc la première config.
  depends_on = [google_api_gateway_api_config.pixel]
}

# Clé API restreinte à cette API uniquement
resource "google_apikeys_key" "pixel" {
  name         = "pixel-api-key"
  display_name = "Clé API pixel"

  restrictions {
    api_targets {
      service = google_api_gateway_api.pixel.managed_service
    }
  }

  depends_on = [google_project_service.pixel_api, google_project_service.apis]
}
