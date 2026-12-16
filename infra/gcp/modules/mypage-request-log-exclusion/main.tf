terraform {
  required_providers {
    google = { source = "hashicorp/google", version = "= 8.5.0" }
  }
}

variable "project_id" {
  description = "GCP project that owns the MyPage API and its request logs."
  type        = string
  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "Use a GCP project ID."
  }
}

variable "enabled" {
  description = "Declare and adopt the existing S04 request-log exclusion."
  type        = bool
  default     = false
  nullable    = false
}

locals {
  # DEV matches the recorded filter of the operator-created exclusion. Production
  # is derived from its recorded condition (the DEV filter with only the project
  # replaced) and is compared with the live one at import. Narrowing it would let
  # OAuth code/state or support queries back into the logs. Queryless API request
  # logs and application, security, audit and system logs stay included.
  request_url_filter = join("\n", [
    "resource.type=\"cloud_run_revision\"",
    "resource.labels.project_id=\"${var.project_id}\"",
    "resource.labels.service_name=\"mypage-api\"",
    "logName=\"projects/${var.project_id}/logs/run.googleapis.com%2Frequests\"",
    "(httpRequest.requestUrl =~ \"/api/auth/youtube/callback([?]|$)\" OR httpRequest.requestUrl =~ \"/api/[^?]*[?]\")",
  ])
}

resource "google_logging_project_exclusion" "sensitive_request_url" {
  count    = var.enabled ? 1 : 0
  project  = var.project_id
  name     = "mypage-sensitive-request-url"
  filter   = local.request_url_filter
  disabled = false

  lifecycle {
    prevent_destroy = true
    # The free-text description is operator documentation, not part of the S04
    # contract. Adoption keeps whatever each environment has.
    ignore_changes = [description]
  }
}
