# https://docs.cloud.google.com/service-usage/docs/enable-disable
# Google Cloud service APIs activation and dependencies.
#
# OpenTofu enables only the APIs this configuration needs. The application image
# contains only public assets and holds no secrets, so it needs no Secret Manager.
# APIs enabled outside OpenTofu (Google defaults, dependencies, or past manual
# work) are not managed here; disabling unused ones is a reviewed owner action.

resource "google_project_service" "artifactregistry" {
  project            = var.project_id
  service            = "artifactregistry.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "bigquery" {
  project            = var.project_id
  service            = "bigquery.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "billingbudgets" {
  project            = var.project_id
  service            = "billingbudgets.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "cloudbilling" {
  project            = var.project_id
  service            = "cloudbilling.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "iam" {
  project            = var.project_id
  service            = "iam.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "iamcredentials" {
  project            = var.project_id
  service            = "iamcredentials.googleapis.com"
  disable_on_destroy = false
}

# Security Token Service exchanges GitHub OIDC tokens for the Workload Identity Federation in wif.tf.
resource "google_project_service" "sts" {
  project            = var.project_id
  service            = "sts.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "logging" {
  project            = var.project_id
  service            = "logging.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "monitoring" {
  project            = var.project_id
  service            = "monitoring.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "run" {
  project            = var.project_id
  service            = "run.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "firestore" {
  project            = var.project_id
  service            = "firestore.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "secretmanager" {
  project            = var.project_id
  service            = "secretmanager.googleapis.com"
  disable_on_destroy = false
}

# Wait for APIs to propagate before dependent resources are created.
resource "time_sleep" "wait_for_apis" {
  create_duration = "30s"

  depends_on = [
    google_project_service.artifactregistry,
    google_project_service.bigquery,
    google_project_service.billingbudgets,
    google_project_service.cloudbilling,
    google_project_service.firestore,
    google_project_service.iam,
    google_project_service.iamcredentials,
    google_project_service.logging,
    google_project_service.monitoring,
    google_project_service.run,
    google_project_service.secretmanager,
    google_project_service.sts,
  ]
}
