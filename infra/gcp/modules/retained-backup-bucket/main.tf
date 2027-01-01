terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "= 8.5.0"
    }
  }
}

variable "project_id" { type = string }
variable "bucket_name" { type = string }
variable "location" { type = string }
variable "storage_class" { type = string }
variable "retention_policy" {
  type    = object({ seconds = number, locked = bool })
  default = null
}
variable "soft_delete_seconds" { type = number }
variable "expire_after_days" {
  description = "Age in days at which exports are deleted automatically. null keeps them until deleted by hand."
  type        = number
  default     = null
  validation {
    condition     = var.expire_after_days == null ? true : var.expire_after_days >= 1 && floor(var.expire_after_days) == var.expire_after_days
    error_message = "Expiration must be a positive whole number of days."
  }
  validation {
    condition = var.expire_after_days == null || var.retention_policy == null ? true : (
      var.retention_policy.seconds <= var.expire_after_days * 86400
    )
    error_message = "The retention policy must not outlast expiration; it would keep exports longer than declared."
  }
  # An estimate, not a guarantee: one assumed day for the asynchronous lifecycle
  # run, whose delay has no published bound; soft delete starts after it.
  validation {
    condition     = var.expire_after_days == null ? true : (var.expire_after_days + 1) * 86400 + var.soft_delete_seconds <= 30 * 86400
    error_message = "Expiration, one assumed day of lifecycle delay and soft delete must total at most 30 days."
  }
}
variable "expire_storage_classes" {
  description = "Limit expiration to these storage classes. Empty means every object in the bucket."
  type        = list(string)
  default     = []
  nullable    = false
  validation {
    condition     = length(var.expire_storage_classes) == 0 || var.expire_after_days != null
    error_message = "Storage classes limit an expiration rule; set expire_after_days as well."
  }
}

resource "google_storage_bucket" "retained" {
  project                     = var.project_id
  name                        = var.bucket_name
  location                    = var.location
  storage_class               = var.storage_class
  force_destroy               = false
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
  default_event_based_hold    = false
  requester_pays              = false

  soft_delete_policy {
    retention_duration_seconds = var.soft_delete_seconds
  }
  dynamic "retention_policy" {
    for_each = var.retention_policy == null ? [] : [var.retention_policy]
    content {
      retention_period = retention_policy.value.seconds
      is_locked        = retention_policy.value.locked
    }
  }
  dynamic "lifecycle_rule" {
    for_each = var.expire_after_days == null ? [] : [var.expire_after_days]
    content {
      action { type = "Delete" }
      condition {
        age = lifecycle_rule.value
        # NOTE: The provider reads every unused condition back as its zero value.
        # Declare them all, or the refresh after an apply reports drift and the
        # normal Plan stops.
        with_state                              = "ANY"
        num_newer_versions                      = 0
        days_since_custom_time                  = 0
        days_since_noncurrent_time              = 0
        size_above_bytes                        = 0
        size_below_bytes                        = 0
        send_age_if_zero                        = false
        send_num_newer_versions_if_zero         = false
        send_days_since_custom_time_if_zero     = false
        send_days_since_noncurrent_time_if_zero = false
        matches_storage_class                   = var.expire_storage_classes
      }
    }
  }
  lifecycle {
    prevent_destroy = true
  }
}
