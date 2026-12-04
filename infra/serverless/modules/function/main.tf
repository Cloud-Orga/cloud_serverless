# main.tf

locals {
  sa_id = "${var.name}-fn-sa"
}

# Build identity, created by the access stack (build.tf). Read rather than written as a string: when access has not been
# applied on this environment yet, the plan fails here with a clear error instead of the builds failing at apply time.
data "google_service_account" "builder" {
  project    = var.project_id
  account_id = "function-builder"
}

# Identité d'exécution dédiée : par défaut elle n'a aucun droit
resource "google_service_account" "this" {
  account_id   = local.sa_id
  display_name = "Identité d'exécution de la fonction ${var.name}"
}

# Droit commun à toutes les fonctions : écrire des logs
resource "google_project_iam_member" "log_writer" {
  project = var.project_id
  role    = "roles/logging.logWriter"
  member  = google_service_account.this.member
}

# Envoi de la télémétrie OpenTelemetry (traces et mesures, en OTLP vers telemetry.googleapis.com)
resource "google_project_iam_member" "telemetry_writer" {
  project = var.project_id
  role    = "roles/telemetry.writer"
  member  = google_service_account.this.member
}

# Le projet de quota des appels à l'API de télémétrie
resource "google_project_iam_member" "telemetry_quota" {
  project = var.project_id
  role    = "roles/serviceusage.serviceUsageConsumer"
  member  = google_service_account.this.member
}

# Zip du code (cmd/ ne sert qu'au lancement local, les tests n'ont rien à faire en production)
data "archive_file" "src" {
  type        = "zip"
  source_dir  = var.source_dir
  output_path = "${path.root}/.build/${var.name}.zip"
  excludes    = ["cmd", "*_test.go"]
}

# Upload du zip : le nom change avec le contenu, ce qui force un redéploiement
resource "google_storage_bucket_object" "src" {
  name   = "${var.name}-${data.archive_file.src.output_md5}.zip"
  bucket = var.source_bucket
  source = data.archive_file.src.output_path
}

# La fonction (Cloud Run functions gen2), privée : aucun invoker public
resource "google_cloudfunctions2_function" "this" {
  name     = var.name
  location = var.region

  # Attend les droits donnés à part (module n'a pas le droit de dépendre de l'IAM qui dépend de lui : on passe par une variable)
  depends_on = [var.wait_for]

  build_config {
    runtime     = var.runtime
    entry_point = var.entry_point
    # dedicated build identity: the default Compute service account (Editor) is no longer used
    service_account = data.google_service_account.builder.name
    source {
      storage_source {
        bucket = var.source_bucket
        object = google_storage_bucket_object.src.name
      }
    }
  }

  service_config {
    service_account_email            = google_service_account.this.email
    available_memory                 = var.memory
    timeout_seconds                  = var.timeout_seconds
    min_instance_count               = var.min_instances
    max_instance_count               = var.max_instances
    max_instance_request_concurrency = var.concurrency
    available_cpu                    = var.cpu
    # OTEL_TRACES_SAMPLER_ARG : part des traces conservées (1 = toutes). La fonction respecte le choix déjà fait par
    # celle qui l'appelle : une trace commencée dans le proxy est conservée de bout en bout, ou pas du tout.
    environment_variables = merge(var.env, { OTEL_TRACES_SAMPLER_ARG = tostring(var.trace_sampling_ratio) })

    # Secrets lus par la plateforme avec l'identité de la fonction (le droit d'accès est donné à part)
    dynamic "secret_environment_variables" {
      for_each = var.secret_env
      content {
        key        = secret_environment_variables.key
        project_id = var.project_id
        secret     = secret_environment_variables.value
        version    = "latest"
      }
    }
  }
}
