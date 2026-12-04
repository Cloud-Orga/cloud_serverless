# output.tf

output "runs_on_labels" {
  value       = { for k, s in helm_release.runner_scale_set : k => s.name }
  description = "Labels to use in runs-on: default (plans, frontend tests) and go (Go tests)"
}

output "go_runner_image" {
  value       = local.go_image
  description = "Image of the Go test runners (built by scripts/build_runner_image.sh)"
}
