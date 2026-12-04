# build.tf

# Identity Cloud Build uses to build the functions, instead of the default Compute service account (which has Editor)
resource "google_service_account" "function_builder" {
  account_id   = "function-builder"
  display_name = "Cloud Build identity for the functions"
}

# What a function build needs: read the sources, push the image, write the build logs
resource "google_project_iam_member" "function_builder" {
  project = var.project_id
  role    = "roles/cloudbuild.builds.builder"
  member  = google_service_account.function_builder.member
}

# The project number names the default Compute service account
data "google_project" "this" {
  project_id = var.project_id
}

# Google gives Editor to the default Compute and App Engine service accounts. Nothing runs as them any more (every
# function, the front and the GKE nodes have their own identity, and the builds use function-builder), and the deployer
# can act as any service account: left there, Editor would be a way around its own limits. Removed, not managed.
# Deleting these resources does not give the role back: that is done by hand (gcloud projects add-iam-policy-binding).
resource "google_project_iam_member_remove" "default_compute_editor" {
  project = var.project_id
  role    = "roles/editor"
  member  = "serviceAccount:${data.google_project.this.number}-compute@developer.gserviceaccount.com"

  # never remove it while the builds still depend on it
  depends_on = [google_project_iam_member.function_builder]
}

resource "google_project_iam_member_remove" "default_appengine_editor" {
  project = var.project_id
  role    = "roles/editor"
  member  = "serviceAccount:${var.project_id}@appspot.gserviceaccount.com"
}
