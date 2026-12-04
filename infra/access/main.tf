# main.tf

# GitHub Actions identity pool: the entry point for OIDC tokens issued by GitHub. This lets CI authenticate to GCP
# without storing any keys.
resource "google_iam_workload_identity_pool" "github" {
  workload_identity_pool_id = "github"
  display_name              = "GitHub Actions"

  depends_on = [google_project_service.bootstrap]
}

# OIDC provider for the pool: it trusts GitHub Actions tokens, but only those from the `github_repo` repository
# (condition on assertion.repository). Tokens from other repositories are rejected.
resource "google_iam_workload_identity_pool_provider" "github" {
  workload_identity_pool_id          = google_iam_workload_identity_pool.github.workload_identity_pool_id
  workload_identity_pool_provider_id = "github-oidc"

  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }

  attribute_mapping = {
    "google.subject"        = "assertion.sub"
    "attribute.repository"  = "assertion.repository"
    "attribute.environment" = "assertion.environment"
  }

  attribute_condition = "assertion.repository == \"${var.github_repo}\" && assertion.environment in ${jsonencode(var.github_environments)}"
}

# Service account impersonated by CI to deploy with Terraform. Its roles are granted below; no key is created for it.
resource "google_service_account" "github_deployer" {
  account_id   = "github-deployer"
  display_name = "Déploiement depuis GitHub Actions"

  depends_on = [google_project_service.bootstrap]
}

# Allows GitHub repository tokens (received by the pool) to impersonate the github-deployer account: this links the
# GitHub identity to the service account.
resource "google_service_account_iam_member" "github_deployer_wif" {
  for_each           = toset(var.github_environments)
  service_account_id = google_service_account.github_deployer.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.github.name}/attribute.environment/${each.value}"
}

# State access: limited to the bucket.
resource "google_storage_bucket_iam_member" "github_deployer_state" {
  bucket = var.state_bucket
  role   = "roles/storage.objectAdmin"
  member = google_service_account.github_deployer.member
}

# Network creation: at the project level.
resource "google_project_iam_member" "github_deployer_network" {
  project = var.project_id
  role    = "roles/compute.networkAdmin"
  member  = google_service_account.github_deployer.member
}


# Read-only project access: required by `terraform plan` to refresh resources.
resource "google_project_iam_member" "github_deployer_viewer" {
  project = var.project_id
  role    = "roles/viewer"
  member  = google_service_account.github_deployer.member
}

# Read IAM policies (project and service accounts): required by `terraform plan` for the access stack.
resource "google_project_iam_member" "github_deployer_security_reviewer" {
  project = var.project_id
  role    = "roles/iam.securityReviewer"
  member  = google_service_account.github_deployer.member
}

# Pub/Sub: CI must be able to create topics, subscriptions, and their IAM permissions.
resource "google_project_iam_member" "github_deployer_pubsub" {
  project = var.project_id
  role    = "roles/pubsub.admin"
  member  = google_service_account.github_deployer.member
}

# GKE: CI must be able to create the cluster and its node pools.
resource "google_project_iam_member" "github_deployer_container" {
  project = var.project_id
  role    = "roles/container.admin"
  member  = google_service_account.github_deployer.member
}

# GKE: attach a service account to the cluster nodes.
resource "google_project_iam_member" "github_deployer_sa_user" {
  project = var.project_id
  role    = "roles/iam.serviceAccountUser"
  member  = google_service_account.github_deployer.member
}

# Enable APIs (container.googleapis.com, etc.) through Terraform.
resource "google_project_iam_member" "github_deployer_service_usage" {
  project = var.project_id
  role    = "roles/serviceusage.serviceUsageAdmin"
  member  = google_service_account.github_deployer.member
}

# Pub/Sub: grant my account access to read and manage topic IAM permissions.
resource "google_project_iam_member" "alexis_pubsub" {
  project = var.project_id
  role    = "roles/pubsub.admin"
  member  = var.admin_member

  depends_on = [google_project_service.bootstrap]
}

# Secret Manager: CI must be able to create secrets and manage their access permissions.
resource "google_project_iam_member" "github_deployer_secretmanager" {
  project = var.project_id
  role    = "roles/secretmanager.admin"
  member  = google_service_account.github_deployer.member
}

# Secret Manager: grant my account permission to manage secret access (the Editor role does not allow this).
resource "google_project_iam_member" "alexis_secretmanager" {
  project = var.project_id
  role    = "roles/secretmanager.admin"
  member  = var.admin_member

  depends_on = [google_project_service.bootstrap]
}

# Firestore: CI must be able to create the database (the Editor role does not allow this).
resource "google_project_iam_member" "github_deployer_datastore" {
  project = var.project_id
  role    = "roles/datastore.owner"
  member  = google_service_account.github_deployer.member
}

# Firestore: grant my account permission to create the database locally (the Editor role does not allow this).
resource "google_project_iam_member" "alexis_datastore" {
  project = var.project_id
  role    = "roles/datastore.owner"
  member  = var.admin_member

  depends_on = [google_project_service.bootstrap]
}

# Serverless stack deployed by CI: one role for each family of resources it creates.
# The right to edit the project IAM policy is granted separately below, limited to the runtime roles of the functions.
locals {
  github_deployer_serverless_roles = toset([
    "roles/run.admin",                 # Cloud Run services for functions and their invocation permissions
    "roles/cloudfunctions.admin",      # second-generation Cloud Functions
    "roles/apigateway.admin",          # API, configuration, and gateway
    "roles/serviceusage.apiKeysAdmin", # API key
    "roles/firebaserules.admin",       # Firestore security rules
    "roles/storage.admin",             # function source bucket
    "roles/artifactregistry.admin",    # frontend image registry (creation and upload)
    "roles/cloudscheduler.admin",      # snapshot scheduler
    "roles/monitoring.editor",         # dashboards, alerts, and notification channels (observability stack)
    "roles/logging.configWriter",      # metrics derived from logs (observability stack)
    "roles/iam.serviceAccountAdmin",   # one service account per function
  ])

  # The only project-level roles the CI stacks grant (serverless: runtime identities of the functions)
  deployer_grantable_roles = [
    "roles/datastore.user",
    "roles/datastore.viewer",
    "roles/logging.logWriter",
    "roles/telemetry.writer",
    "roles/serviceusage.serviceUsageConsumer",
  ]
}

# The deployer may edit the project IAM policy, but only to grant or revoke the roles above: it can no longer give
# itself (or anyone) Owner, Editor or any admin role.
resource "google_project_iam_member" "github_deployer_project_iam_admin" {
  project = var.project_id
  role    = "roles/resourcemanager.projectIamAdmin"
  member  = google_service_account.github_deployer.member

  condition {
    title       = "only-function-runtime-roles"
    description = "Grant only the runtime roles of the functions"
    expression  = "api.getAttribute('iam.googleapis.com/modifiedGrantsByRole', []).hasOnly([${join(", ", formatlist("'%s'", local.deployer_grantable_roles))}])"
  }
}

# Grants the deployer each role listed above (one binding per role), providing what it needs to deploy the serverless,
# frontend, and observability stacks.
resource "google_project_iam_member" "github_deployer_serverless" {
  for_each = local.github_deployer_serverless_roles

  project = var.project_id
  role    = each.value
  member  = google_service_account.github_deployer.member
}
