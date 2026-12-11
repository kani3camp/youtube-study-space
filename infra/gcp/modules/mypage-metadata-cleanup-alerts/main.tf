terraform {
  required_providers {
    google = { source = "hashicorp/google", version = "= 8.5.0" }
  }
}

variable "project_id" { type = string }

variable "environment" {
  type = string
  validation {
    condition     = contains(["development", "production"], var.environment)
    error_message = "Use the explicit target environment."
  }
}

variable "region" {
  description = "Location of both metadata cleanup Cloud Run Jobs."
  type        = string
  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]$", var.region))
    error_message = "Use a Cloud Run region name."
  }
}

variable "enabled" {
  description = "Create the policies only after the first successful cleanup run; health reports never_succeeded until then."
  type        = bool
  default     = false
  nullable    = false
}

variable "notification_channel" {
  description = "An existing channel owned in the same project. This module never creates or verifies a channel."
  type        = string
  sensitive   = true
  default     = null
}

locals {
  # Must stay non-empty. The Monitoring API omits empty userLabels, so with an
  # empty map provider 8.5.0 stores null right after create but {} on every
  # later read. The normal Plan path rejects that refresh drift, which would
  # stop every Plan of the root after the first create.
  user_labels = {
    managed_by = "terraform"
    component  = "mypage-metadata-cleanup"
  }
  # Job names are fixed by the MyPage platform runtime and the cleanup command.
  jobs = {
    cleanup = "mypage-metadata-cleanup"
    health  = "mypage-metadata-health"
  }
  job_filter      = "resource.type = \"cloud_run_job\" AND resource.labels.location = \"${var.region}\""
  execution_count = "metric.type = \"run.googleapis.com/job/completed_execution_count\""
  # The recorder writes this log through entries:write. Cloud Run also ingests
  # the health result line from stdout, so the log name must stay in the filter.
  health_log = "projects/${var.project_id}/logs/mypage-metadata-cleanup-health"
  runbook    = "Runbook: docs/mypage/release/metadata-monitoring.md (repository kani3camp/youtube-study-space)."

  # A metric-absence window is at most 23.5 hours and alignment plus window at
  # most 25 hours. Health runs every 6 hours, so 13 hours tolerates one missed
  # run. Cleanup runs every 12 hours; one missed run already breaks the daily
  # requirement, matching the health check's 23-hour heartbeat.
  absence = {
    health = {
      job      = local.jobs.health
      duration = "46800s"
      label    = "no successful health check for 13 hours"
    }
    cleanup = {
      job      = local.jobs.cleanup
      duration = "84600s"
      label    = "no successful cleanup run for 23.5 hours"
    }
  }
  # Periodic jobs report sparse DELTA points. A 10-minute sliding sum keeps one
  # event visible for the 60-second retest; once data stops, the inactive
  # missing-data evaluation closes the alert so the next event notifies again.
  alignment_period = "600s"
  channel_owned    = var.notification_channel == null ? false : startswith(var.notification_channel, "projects/${var.project_id}/notificationChannels/")
  event_auto_close = "1800s"
}

resource "google_logging_metric" "health_alert" {
  count       = var.enabled ? 1 : 0
  project     = var.project_id
  name        = "mypage-metadata-cleanup-health-alerts"
  description = "Health signals of the MyPage metadata cleanup with alert=true."
  filter      = "logName = \"${local.health_log}\" AND resource.type = \"cloud_run_job\" AND jsonPayload.alert = true"
  label_extractors = {
    reason = "EXTRACT(jsonPayload.reason)"
  }
  metric_descriptor {
    metric_kind = "DELTA"
    value_type  = "INT64"
    unit        = "1"
    labels {
      key         = "reason"
      value_type  = "STRING"
      description = "Allow-listed health reason."
    }
  }
  lifecycle {
    precondition {
      condition     = local.channel_owned
      error_message = "Enabled alerts require an owned notification channel in the target project."
    }
  }
}

resource "google_monitoring_alert_policy" "health_alert" {
  count                 = var.enabled ? 1 : 0
  project               = var.project_id
  display_name          = "[${var.environment}] MyPage metadata cleanup health warning"
  combiner              = "OR"
  enabled               = true
  notification_channels = [var.notification_channel]
  user_labels           = local.user_labels

  conditions {
    display_name = "Health signal reported alert=true"
    condition_threshold {
      filter                  = "metric.type = \"logging.googleapis.com/user/${google_logging_metric.health_alert[0].name}\" AND resource.type = \"cloud_run_job\""
      comparison              = "COMPARISON_GT"
      threshold_value         = 0
      duration                = "60s"
      evaluation_missing_data = "EVALUATION_MISSING_DATA_INACTIVE"
      aggregations {
        alignment_period     = local.alignment_period
        per_series_aligner   = "ALIGN_SUM"
        cross_series_reducer = "REDUCE_SUM"
        group_by_fields      = ["resource.label.job_name", "metric.label.reason"]
      }
      trigger { count = 1 }
    }
  }

  documentation {
    content   = "[${var.environment}] The metadata cleanup health signal from $${resource.label.job_name} reported alert=true (reason: $${metric.label.reason}). Entries become eligible for deletion 29 days after fetch and must be deleted within the 30-day retention limit; check that cleanup is still on schedule (reason retention_deadline means data older than 30 days was found). ${local.runbook}"
    mime_type = "text/markdown"
  }

  alert_strategy {
    auto_close           = local.event_auto_close
    notification_prompts = ["OPENED"]
  }

  lifecycle {
    precondition {
      condition     = local.channel_owned
      error_message = "Enabled alerts require an owned notification channel in the target project."
    }
  }
}

resource "google_monitoring_alert_policy" "execution_failed" {
  count                 = var.enabled ? 1 : 0
  project               = var.project_id
  display_name          = "[${var.environment}] MyPage metadata cleanup job execution failed"
  combiner              = "OR"
  enabled               = true
  notification_channels = [var.notification_channel]
  user_labels           = local.user_labels

  conditions {
    # The complement of missing_success: any non-success result counts, so an
    # unobserved spelling of a failure value is never silently missed.
    display_name = "Cleanup or health execution did not succeed"
    condition_threshold {
      filter                  = "${local.execution_count} AND ${local.job_filter} AND resource.labels.job_name = one_of(\"${local.jobs.cleanup}\", \"${local.jobs.health}\") AND metric.labels.result != \"succeeded\""
      comparison              = "COMPARISON_GT"
      threshold_value         = 0
      duration                = "60s"
      evaluation_missing_data = "EVALUATION_MISSING_DATA_INACTIVE"
      aggregations {
        alignment_period     = local.alignment_period
        per_series_aligner   = "ALIGN_SUM"
        cross_series_reducer = "REDUCE_SUM"
        group_by_fields      = ["resource.label.job_name"]
      }
      trigger { count = 1 }
    }
  }

  documentation {
    content   = "[${var.environment}] An execution of $${resource.label.job_name} did not succeed. Check the execution logs; the next scheduled run retries. ${local.runbook}"
    mime_type = "text/markdown"
  }

  alert_strategy {
    auto_close           = local.event_auto_close
    notification_prompts = ["OPENED"]
  }

  lifecycle {
    precondition {
      condition     = local.channel_owned
      error_message = "Enabled alerts require an owned notification channel in the target project."
    }
  }
}

resource "google_monitoring_alert_policy" "missing_success" {
  for_each              = var.enabled ? local.absence : {}
  project               = var.project_id
  display_name          = "[${var.environment}] MyPage metadata cleanup: ${each.value.label}"
  combiner              = "OR"
  enabled               = true
  notification_channels = [var.notification_channel]
  user_labels           = local.user_labels

  conditions {
    display_name = "No succeeded execution of ${each.value.job}"
    condition_absent {
      filter   = "${local.execution_count} AND ${local.job_filter} AND resource.labels.job_name = \"${each.value.job}\" AND metric.labels.result = \"succeeded\""
      duration = each.value.duration
      aggregations {
        alignment_period     = local.alignment_period
        per_series_aligner   = "ALIGN_SUM"
        cross_series_reducer = "REDUCE_SUM"
        group_by_fields      = ["resource.label.job_name"]
      }
      trigger { count = 1 }
    }
  }

  documentation {
    content   = "[${var.environment}] ${each.value.job} has had ${each.value.label}. The scheduler, its invoker permission or the job may be stopped; health warnings cannot be delivered while health is silent. ${local.runbook}"
    mime_type = "text/markdown"
  }

  alert_strategy {
    auto_close           = "604800s"
    notification_prompts = ["OPENED", "CLOSED"]
  }

  lifecycle {
    precondition {
      condition     = local.channel_owned
      error_message = "Enabled alerts require an owned notification channel in the target project."
    }
  }
}

output "policy_names" {
  description = "Created policy IDs, keyed by alert kind."
  value = merge(
    { for policy in google_monitoring_alert_policy.health_alert : "health_alert" => policy.name },
    { for policy in google_monitoring_alert_policy.execution_failed : "execution_failed" => policy.name },
    { for key, policy in google_monitoring_alert_policy.missing_success : "missing_${key}" => policy.name },
  )
}
