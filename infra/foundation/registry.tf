# registry.tf

# Enables the Artifact Registry API (also enabled by the frontend stack; never disabled on destroy, so the two stacks
# do not fight over it)
resource "google_project_service" "artifactregistry" {
  service            = "artifactregistry.googleapis.com"
  disable_on_destroy = false
}

# Registry of our runner images (the Go test runners' image, built by scripts/build_runner_image.sh). In this stack
# so that it exists before the runners stack points a scale set at it.
resource "google_artifact_registry_repository" "runner_images" {
  repository_id = "runner-images"
  location      = var.region
  format        = "DOCKER"
  description   = "Images of the self-hosted GitHub runners"

  depends_on = [google_project_service.artifactregistry]
}

# The nodes pull the runner image with their own service account, whose default role cannot read Artifact Registry:
# read access to this repository only
resource "google_artifact_registry_repository_iam_member" "nodes_pull_runner_images" {
  repository = google_artifact_registry_repository.runner_images.name
  location   = google_artifact_registry_repository.runner_images.location
  role       = "roles/artifactregistry.reader"
  member     = "serviceAccount:${var.node_service_account}"
}
