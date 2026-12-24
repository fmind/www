# Dedicated Cloud Run service, Firestore database, and Secret Manager secrets for elec.fmind.dev.
# Kept strictly isolated from the www-fmind-dev portfolio runtime identity and code.

locals {
  elec_labels = {
    env         = "production"
    service     = "elec"
    owner       = "fmind"
    cost-center = "www"
  }
  elec_secret_ids = toset([
    "elec-enedis-client-id",
    "elec-enedis-client-secret",
    "elec-cookie-key",
  ])
}

resource "google_service_account" "elec_run_sa" {
  account_id   = "elec-run"
  display_name = "Cloud Run Service Account for elec"
  depends_on   = [time_sleep.wait_for_apis]
}

resource "google_firestore_database" "default" {
  project                 = var.project_id
  name                    = "(default)"
  location_id             = var.region
  type                    = "FIRESTORE_NATIVE"
  delete_protection_state = "DELETE_PROTECTION_ENABLED"
  deletion_policy         = "ABANDON"
  depends_on              = [time_sleep.wait_for_apis]
}

resource "google_firestore_field" "consents_purge_at_ttl" {
  project    = var.project_id
  database   = google_firestore_database.default.name
  collection = "consents"
  field      = "purge_at"
  ttl_config {}
  depends_on = [google_firestore_database.default]
}

resource "google_project_iam_member" "elec_firestore_user" {
  project = var.project_id
  role    = "roles/datastore.user"
  member  = "serviceAccount:${google_service_account.elec_run_sa.email}"
}

resource "google_secret_manager_secret" "elec" {
  for_each  = local.elec_secret_ids
  project   = var.project_id
  secret_id = each.value
  labels    = local.elec_labels

  replication {
    user_managed {
      replicas {
        location = var.region
      }
    }
  }

  depends_on = [time_sleep.wait_for_apis]
}

resource "google_secret_manager_secret_iam_member" "elec_accessor" {
  for_each  = google_secret_manager_secret.elec
  project   = var.project_id
  secret_id = each.value.secret_id
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${google_service_account.elec_run_sa.email}"
}

resource "google_cloud_run_v2_service" "elec" {
  name                = "elec"
  location            = var.region
  ingress             = "INGRESS_TRAFFIC_ALL"
  deletion_protection = true
  labels              = local.elec_labels

  scaling {
    min_instance_count = 0
    max_instance_count = 2
  }

  template {
    service_account                  = google_service_account.elec_run_sa.email
    max_instance_request_concurrency = 32
    timeout                          = "30s"

    scaling {
      min_instance_count = 0
      max_instance_count = 2
    }

    containers {
      image = var.elec_image_uri
      ports {
        container_port = 8080
      }
      resources {
        limits = {
          cpu    = "1"
          memory = "256Mi"
        }
        cpu_idle          = true
        startup_cpu_boost = true
      }

      env {
        name  = "ENVIRONMENT"
        value = "production"
      }
      env {
        name  = "GOOGLE_CLOUD_PROJECT"
        value = var.project_id
      }
      env {
        name  = "PUBLIC_BASE_URL"
        value = "https://elec.${var.apex_domain}"
      }
      env {
        name  = "ENEDIS_ENV"
        value = var.elec_enedis_env
      }
      env {
        name  = "DAILY_QUOTA"
        value = "50"
      }
      env {
        name  = "GOMEMLIMIT"
        value = "210MiB"
      }
      env {
        name = "ENEDIS_CLIENT_ID"
        value_source {
          secret_key_ref {
            secret  = google_secret_manager_secret.elec["elec-enedis-client-id"].secret_id
            version = "latest"
          }
        }
      }
      env {
        name = "ENEDIS_CLIENT_SECRET"
        value_source {
          secret_key_ref {
            secret  = google_secret_manager_secret.elec["elec-enedis-client-secret"].secret_id
            version = "latest"
          }
        }
      }
      env {
        name = "COOKIE_KEY"
        value_source {
          secret_key_ref {
            secret  = google_secret_manager_secret.elec["elec-cookie-key"].secret_id
            version = "latest"
          }
        }
      }

      startup_probe {
        initial_delay_seconds = 0
        timeout_seconds       = 3
        period_seconds        = 5
        failure_threshold     = 6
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
      template[0].containers[0].image,
      template[0].labels,
      template[0].revision,
      traffic,
    ]
  }

  depends_on = [
    google_firestore_database.default,
    google_project_iam_member.elec_firestore_user,
    google_secret_manager_secret_iam_member.elec_accessor,
  ]
}

resource "google_cloud_run_v2_service_iam_member" "elec_noauth" {
  location = var.region
  name     = google_cloud_run_v2_service.elec.name
  role     = "roles/run.invoker"
  member   = "allUsers"
}

resource "google_cloud_run_domain_mapping" "elec" {
  location = var.region
  name     = "elec.${var.apex_domain}"

  metadata {
    namespace = var.project_id
  }

  spec {
    route_name = google_cloud_run_v2_service.elec.name
  }

  lifecycle {
    ignore_changes  = [spec[0].certificate_mode]
    prevent_destroy = true
  }
}
