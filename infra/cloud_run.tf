# https://registry.terraform.io/providers/hashicorp/google/latest/docs/resources/cloud_run_v2_service
# Cloud Run service deployment and its public-access IAM policy.

resource "google_cloud_run_v2_service" "web" {
  name                = var.service_name
  location            = var.region
  ingress             = "INGRESS_TRAFFIC_ALL"
  deletion_protection = true
  labels              = local.default_labels

  # Bound the whole service, including traffic splits between revisions.
  scaling {
    min_instance_count = 0
    max_instance_count = 5
  }

  template {
    service_account = google_service_account.cloudrun_sa.email

    # With the Go runtime and pooled dynamic gzip, a single 1 vCPU instance
    # sustains ~410 req/s on /sites/llm-self-hosting/ and ~986 req/s on /.
    # Concurrency 64 absorbs page-load asset bursts and crawler spikes on one
    # instance while CPU-based autoscaling still adds instances up to five.
    max_instance_request_concurrency = 64

    # No request legitimately runs long, so cap Cloud Run's request timeout well
    # below the 300s default to fail fast at the platform boundary.
    timeout = "30s"

    scaling {
      # Scale to zero when idle (min 0); allow a few instances so a traffic
      # spike is absorbed instead of throttled against a single-container ceiling.
      max_instance_count = 5
      min_instance_count = 0
    }

    containers {
      image = var.image_uri
      ports {
        container_port = 8080
      }
      resources {
        limits = {
          # With GOMEMLIMIT=210MiB and GOMAXPROCS=1, the Go server idles near
          # 76 MiB RSS, peaks near 97 MiB (VmHWM), and settles near 83 MiB at
          # concurrency 64 with pooled gzip (~1,858 req/s mixed HTML/JSON/MCP).
          # 256Mi leaves comfortable headroom without over-allocating memory.
          cpu    = "1"
          memory = "256Mi"
        }
        cpu_idle          = true
        startup_cpu_boost = true
      }

      # Runtime configuration for the Go HTTP server (Twelve-Factor env). The
      # image also defaults ENVIRONMENT=production, but declaring it here keeps
      # the deployed contract explicit and drift-visible.
      env {
        name  = "ENVIRONMENT"
        value = "production"
      }
      # Cloud Run does not set the project ID; logs need it to name their trace
      # (projects/<id>/traces/<trace-id>) for request correlation.
      env {
        name  = "GOOGLE_CLOUD_PROJECT"
        value = var.project_id
      }
      # Cap Go GC memory target at ~82% of the 256Mi container limit to avoid OOM kills.
      env {
        name  = "GOMEMLIMIT"
        value = "210MiB"
      }
      startup_probe {
        initial_delay_seconds = 0
        timeout_seconds       = 3
        period_seconds        = 5
        # Go cold starts finish in ~1-2s; six 5s probes keep scale-to-zero
        # with a 30s readiness budget for startup variance.
        failure_threshold = 6
        http_get {
          path = "/health"
        }
      }
      liveness_probe {
        timeout_seconds   = 3
        period_seconds    = 30
        failure_threshold = 3
        http_get {
          path = "/health"
        }
      }
    }
  }

  lifecycle {
    ignore_changes = [
      client,
      client_version,
      # The live image is rolled by CI (build -> push -> deploy); Terraform owns
      # the service shape, not the image tag.
      template[0].containers[0].image,
      template[0].labels,
      # Cloud Run assigns this identity when CI rolls the image. Resetting it
      # to the unset configuration would otherwise cause perpetual plan drift.
      template[0].revision,
      # CI pins traffic to the exact verified revision and moves the candidate
      # tag; an apply must never route traffic to an unverified revision.
      traffic,
    ]
  }

  depends_on = [time_sleep.wait_for_apis]
}

# Public, unauthenticated access (this is a public website).
resource "google_cloud_run_v2_service_iam_member" "noauth" {
  location = var.region
  name     = google_cloud_run_v2_service.web.name
  role     = "roles/run.invoker"
  member   = "allUsers"
}
