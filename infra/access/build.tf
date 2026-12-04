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
