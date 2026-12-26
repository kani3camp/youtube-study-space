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
  description = "Location of the mypage-api Cloud Run Service."
  type        = string
  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]$", var.region))
    error_message = "Use a Cloud Run region name."
  }
}

variable "public_host" {
  description = "Public Hosting host of MyPage. The Service rejects requests sent straight to its run.app host."
  type        = string
  validation {
    condition     = can(regex("^[a-z0-9-]+(\\.[a-z0-9-]+)+$", var.public_host)) && !endswith(var.public_host, ".run.app")
    error_message = "Use the public Hosting host name without a scheme, port or path."
  }
}

variable "enabled" {
  description = "Create the uptime check and both policies only after MyPage answers on the public host."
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
  # Must stay non-empty: provider 8.5.0 stores an empty map as null right after
  # create but as {} on later reads, and the normal Plan path rejects that drift.
  user_labels = {
    managed_by = "terraform"
    component  = "mypage-outage"
  }
  channel_owned = var.notification_channel == null ? false : startswith(var.notification_channel, "projects/${var.project_id}/notificationChannels/")

  # The runbook is a public document of this repository. The fragment is GitHub's
  # anchor of the heading, which drops the middle dot.
  runbook    = "[急いで止める・戻す](https://github.com/kani3camp/youtube-study-space/blob/dev/docs/mypage/release/e2e.md#${urlencode("急いで止める戻す")})"
  public_url = "https://${var.public_host}"
}

# The path goes through DNS, TLS, Hosting, its rewrite, Cloud Run and one
# Firestore read, and needs neither sign-in nor App Check. During maintenance it
# still answers 200, so planned maintenance does not count as an outage.
resource "google_monitoring_uptime_check_config" "public" {
  count            = var.enabled ? 1 : 0
  project          = var.project_id
  display_name     = "[${var.environment}] MyPage public status"
  period           = "300s"
  selected_regions = ["ASIA_PACIFIC", "EUROPE", "USA_OREGON"]
  # Longer than a cold start: up to 10 seconds of startup and 5 of the read.
  timeout     = "30s"
  user_labels = local.user_labels

  http_check {
    path           = "/api/public/mypage-status"
    port           = 443
    request_method = "GET"
    use_ssl        = true
    validate_ssl   = true
    accepted_response_status_codes { status_value = 200 }
  }

  monitored_resource {
    type = "uptime_url"
    labels = {
      project_id = var.project_id
      host       = var.public_host
    }
  }

  # Without the rewrite, Hosting would answer this path with the app shell and 200.
  content_matchers {
    content = "\"maintenanceEnabled\":"
    matcher = "CONTAINS_STRING"
  }

  lifecycle {
    precondition {
      condition     = local.channel_owned
      error_message = "Enabled alerts require an owned notification channel in the target project."
    }
  }
}

resource "google_monitoring_alert_policy" "unreachable" {
  count                 = var.enabled ? 1 : 0
  project               = var.project_id
  display_name          = "[${var.environment}] マイページが外から見て応答しません"
  combiner              = "OR"
  enabled               = true
  notification_channels = [var.notification_channel]
  user_labels           = local.user_labels

  conditions {
    display_name = "2 か所以上からの確認に続けて失敗"
    condition_threshold {
      filter          = "metric.type = \"monitoring.googleapis.com/uptime_check/check_passed\" AND resource.type = \"uptime_url\" AND metric.labels.check_id = \"${google_monitoring_uptime_check_config.public[0].uptime_check_id}\""
      comparison      = "COMPARISON_GT"
      threshold_value = 1
      # One failed round stays the latest result for one 300-second period. The
      # retest is longer, so while results keep arriving, two locations must still
      # be failing after the next round.
      duration = "360s"
      # If the checkers go quiet, an open alert stays open instead of claiming
      # recovery. Missing results do not reset the retest either: going quiet right
      # after one failed round can open the alert, which errs towards notifying.
      evaluation_missing_data = "EVALUATION_MISSING_DATA_NO_OP"
      aggregations {
        alignment_period     = "1200s"
        per_series_aligner   = "ALIGN_NEXT_OLDER"
        cross_series_reducer = "REDUCE_COUNT_FALSE"
        group_by_fields      = ["resource.label.host"]
      }
      trigger { count = 1 }
    }
  }

  documentation {
    content = trimspace(<<-EOT
      マイページ（${var.environment}）が、外から見て数分以上応答していません。画面か API のどちらか、または両方が使えない状態です。

      **最初に見る所**

      1. ${local.public_url} を開く。開かなければ、Firebase Hosting・ドメイン・証明書を調べる。
      2. 開けば、${local.public_url}/api/public/mypage-status を開く。JSON でなく画面（HTML）が返れば、Hosting の転送の設定を疑う。
      3. エラーが返れば、Cloud Run の `mypage-api` のリビジョンとログを調べる。直前に配備していれば、まず配備を疑う。
      4. どこにも変わった所がなければ、Google Cloud と Firebase の障害情報を見る。

      **止める・戻す**: ${local.runbook}

      自分で公開を止めている間も、この知らせは鳴ります。直ると、閉じた知らせが届きます。
    EOT
    )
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

resource "google_monitoring_alert_policy" "api_errors" {
  count                 = var.enabled ? 1 : 0
  project               = var.project_id
  display_name          = "[${var.environment}] マイページの API がエラーを返し続けています"
  combiner              = "OR"
  enabled               = true
  notification_channels = [var.notification_channel]
  user_labels           = local.user_labels

  conditions {
    display_name = "API の 5xx が続いている"
    condition_threshold {
      filter     = "metric.type = \"run.googleapis.com/request_count\" AND resource.type = \"cloud_run_revision\" AND resource.labels.service_name = \"mypage-api\" AND resource.labels.location = \"${var.region}\" AND metric.labels.response_code_class = \"5xx\""
      comparison = "COMPARISON_GT"
      # A count, not a ratio: with few visitors one failure can be 100 percent.
      threshold_value = 1
      # Longer than the alignment period by 60 seconds, so failures bunched
      # within a minute leave the window before the alert opens.
      duration = "360s"
      # NO_OP would let a short burst open the alert after its data stops.
      evaluation_missing_data = "EVALUATION_MISSING_DATA_INACTIVE"
      aggregations {
        alignment_period     = "300s"
        per_series_aligner   = "ALIGN_SUM"
        cross_series_reducer = "REDUCE_SUM"
        group_by_fields      = ["resource.label.service_name"]
      }
      trigger { count = 1 }
    }
  }

  documentation {
    content = trimspace(<<-EOT
      マイページ（${var.environment}）の API が、数分以上エラー（5xx）を返し続けています。利用者が少ない時間は、1 人だけに起きている場合もあります。

      **最初に見る所**

      1. ${local.public_url} を開いてログインし、自分も使えないかを確かめる。メンテナンス中なら、受け付けを断る 503 を数えている場合がある。
      2. Cloud Run の `mypage-api` のログを 5xx で絞り、どの操作で起きているかを見る。
      3. 直前に配備していれば、まず配備を疑う。していなければ、Google Cloud の障害情報を見る。

      **止める・戻す**: ${local.runbook}

      閉じた知らせは、エラーが止まったことだけを示します。使う人がいなくなっただけの場合もあるので、画面を開いて確かめてください。
    EOT
    )
    mime_type = "text/markdown"
  }

  alert_strategy {
    auto_close           = "1800s"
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
    { for policy in google_monitoring_alert_policy.unreachable : "unreachable" => policy.name },
    { for policy in google_monitoring_alert_policy.api_errors : "api_errors" => policy.name },
  )
}
