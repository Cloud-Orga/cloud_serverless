# main.tf

locals {
  arc_charts = "oci://ghcr.io/actions/actions-runner-controller-charts"

  # The Go runners' image: its Dockerfile is the single source of the runner version, and its tag is a hash of the
  # Dockerfile, so any change to it means a new image (built by scripts/build_runner_image.sh before this stack)
  dockerfile     = file("${path.module}/image/Dockerfile")
  runner_version = regex("ARG RUNNER_VERSION=(\\S+)", local.dockerfile)[0]
  go_image_tag   = substr(sha256(local.dockerfile), 0, 12)
  go_image       = "${var.region}-docker.pkg.dev/${var.project_id}/runner-images/go-runner:${local.go_image_tag}"

  # Two kinds of runners, one scale set each; the scale set name is the runs-on label.
  # Both share the runner node pool: its node cap bounds the total, pods wait for room when it is full.
  # An e2-standard-2 node leaves about 1.5 CPU to the runners once GKE's own pods are placed.
  scale_sets = {
    # Terraform plans, frontend tests, load demo: the official image, 2 runners per node
    default = {
      name        = var.runner_scale_set_name
      image       = "ghcr.io/actions/actions-runner:${local.runner_version}"
      max_runners = var.max_runners
      cpu         = "700m"
      memory      = "2Gi"
      mem_limit   = "3Gi"
    }
    # Go tests: our image (gcc for -race), 1 runner per node because -race is CPU and memory heavy
    go = {
      name        = "${var.runner_scale_set_name}-go"
      image       = local.go_image
      max_runners = var.max_runners_go
      cpu         = "1400m"
      memory      = "2Gi"
      mem_limit   = "4Gi"
    }
  }
}

# 1. The controller: manages the runner scale sets. No toleration, so it lands on the system pool.
resource "helm_release" "arc_controller" {
  name             = "arc"
  namespace        = "arc-systems"
  create_namespace = true
  repository       = local.arc_charts
  chart            = "gha-runner-scale-set-controller"
  version          = var.arc_chart_version
}

# 2. The GitHub App credentials, read from Secret Manager and handed to ARC as a Kubernetes secret
data "google_secret_manager_secret_version" "github_app_key" {
  secret = var.github_app_private_key_secret
}

# The Kubernetes namespace where the ephemeral runner pods run, separate from the controller's namespace.
resource "kubernetes_namespace" "runners" {
  metadata {
    name = "arc-runners"
  }
}

# The GitHub App credentials as a Kubernetes secret, with the key names the runner chart expects. Its value comes
# from Secret Manager, so it also sits in this stack's Terraform state.
resource "kubernetes_secret" "github_app" {
  metadata {
    name      = "github-app"
    namespace = kubernetes_namespace.runners.metadata[0].name
  }

  # key names expected by the gha-runner-scale-set chart
  data = {
    github_app_id              = var.github_app_id
    github_app_installation_id = var.github_app_installation_id
    github_app_private_key     = data.google_secret_manager_secret_version.github_app_key.secret_data
  }
}

# 3. The runner scale sets (see local.scale_sets): one ephemeral runner pod per job, 0 when idle.
resource "helm_release" "runner_scale_set" {
  for_each = local.scale_sets

  name       = each.value.name
  namespace  = kubernetes_namespace.runners.metadata[0].name
  repository = local.arc_charts
  chart      = "gha-runner-scale-set"
  version    = var.arc_chart_version

  values = [yamlencode({
    githubConfigUrl    = var.github_config_url
    githubConfigSecret = kubernetes_secret.github_app.metadata[0].name
    minRunners         = 0
    maxRunners         = each.value.max_runners

    template = {
      spec = {
        # only on the runner pool: its label attracts, its taint keeps everything else away
        nodeSelector = { workload = "runners" }
        tolerations = [{
          key      = "workload"
          operator = "Equal"
          value    = "runners"
          effect   = "NoSchedule"
        }]
        containers = [{
          name    = "runner"
          image   = each.value.image
          command = ["/home/runner/run.sh"]
          resources = {
            requests = { cpu = each.value.cpu, memory = each.value.memory }
            limits   = { memory = each.value.mem_limit }
          }
        }]
      }
    }
  })]

  # the scale set needs the controller's custom resources; on destroy, removed before the controller
  depends_on = [helm_release.arc_controller]
}

# The single scale set of before becomes the "default" one: updated in place, not destroyed and recreated
moved {
  from = helm_release.runner_scale_set
  to   = helm_release.runner_scale_set["default"]
}
