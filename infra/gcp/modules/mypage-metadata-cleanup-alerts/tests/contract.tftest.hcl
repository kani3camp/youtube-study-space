mock_provider "google" {}

variables {
  project_id  = "cleanup-test-dev"
  environment = "development"
  region      = "asia-southeast2"
}

run "default_is_inert" {
  command = plan
  variables {
    notification_channel = "projects/cleanup-test-dev/notificationChannels/verified-fixture"
  }
  assert {
    condition = (length(google_logging_metric.health_alert) == 0 && length(google_monitoring_alert_policy.health_alert) == 0 &&
      length(google_monitoring_alert_policy.execution_failed) == 0 && length(google_monitoring_alert_policy.missing_success) == 0 &&
    length(output.policy_names) == 0)
    error_message = "Alerts must stay absent until explicitly enabled."
  }
}

run "development_alerts_notify_the_owned_channel" {
  command = plan
  variables {
    enabled              = true
    notification_channel = "projects/cleanup-test-dev/notificationChannels/verified-fixture"
  }
  assert {
    condition = alltrue([
      for policy in concat(google_monitoring_alert_policy.health_alert, google_monitoring_alert_policy.execution_failed, values(google_monitoring_alert_policy.missing_success)) :
      policy.enabled && policy.combiner == "OR" && startswith(policy.display_name, "[development] MyPage metadata cleanup") &&
      nonsensitive(policy.notification_channels) == tolist(["projects/cleanup-test-dev/notificationChannels/verified-fixture"]) &&
      length(policy.conditions) == 1
    ]) && length(google_monitoring_alert_policy.missing_success) == 2
    error_message = "Every enabled alert notifies only the owned channel with one condition."
  }
  assert {
    condition = alltrue([
      for policy in concat(google_monitoring_alert_policy.health_alert, google_monitoring_alert_policy.execution_failed, values(google_monitoring_alert_policy.missing_success)) :
      length(policy.user_labels) > 0
    ])
    error_message = "Every alert policy carries non-empty user labels; an empty map reads back as null after create and as {} later, which the normal Plan path rejects as refresh drift."
  }
  assert {
    condition = (google_logging_metric.health_alert[0].filter == "logName = \"projects/cleanup-test-dev/logs/mypage-metadata-cleanup-health\" AND resource.type = \"cloud_run_job\" AND jsonPayload.alert = true" &&
      google_logging_metric.health_alert[0].label_extractors == tomap({ reason = "EXTRACT(jsonPayload.reason)" }) &&
    google_monitoring_alert_policy.health_alert[0].conditions[0].condition_threshold[0].filter == "metric.type = \"logging.googleapis.com/user/mypage-metadata-cleanup-health-alerts\" AND resource.type = \"cloud_run_job\"")
    error_message = "Health warnings count only alert=true entries of the recorder's log name."
  }
  assert {
    condition     = strcontains(google_monitoring_alert_policy.execution_failed[0].conditions[0].condition_threshold[0].filter, "resource.labels.location = \"asia-southeast2\" AND resource.labels.job_name = one_of(\"mypage-metadata-cleanup\", \"mypage-metadata-health\") AND metric.labels.result != \"succeeded\"")
    error_message = "Failures cover both jobs in the environment's region."
  }
  assert {
    condition = (google_monitoring_alert_policy.missing_success["health"].conditions[0].condition_absent[0].duration == "46800s" &&
      google_monitoring_alert_policy.missing_success["cleanup"].conditions[0].condition_absent[0].duration == "84600s" &&
      strcontains(google_monitoring_alert_policy.missing_success["health"].conditions[0].condition_absent[0].filter, "resource.labels.job_name = \"mypage-metadata-health\" AND metric.labels.result = \"succeeded\"") &&
    strcontains(google_monitoring_alert_policy.missing_success["cleanup"].conditions[0].condition_absent[0].filter, "resource.labels.job_name = \"mypage-metadata-cleanup\" AND metric.labels.result = \"succeeded\""))
    error_message = "Silent failures are detected by the absence of succeeded executions."
  }
}

run "production_values_are_parameters" {
  command = plan
  variables {
    project_id           = "cleanup-test-prod"
    environment          = "production"
    region               = "asia-northeast2"
    enabled              = true
    notification_channel = "projects/cleanup-test-prod/notificationChannels/verified-fixture"
  }
  assert {
    condition = (startswith(google_monitoring_alert_policy.execution_failed[0].display_name, "[production]") &&
      strcontains(google_logging_metric.health_alert[0].filter, "projects/cleanup-test-prod/logs/mypage-metadata-cleanup-health") &&
    strcontains(google_monitoring_alert_policy.missing_success["cleanup"].conditions[0].condition_absent[0].filter, "resource.labels.location = \"asia-northeast2\""))
    error_message = "Environment, project and region are parameters of one definition."
  }
}

run "missing_notification_channel_is_rejected" {
  command = plan
  variables {
    enabled = true
  }
  # The health policy depends on the metric, so the metric's check stops it first.
  expect_failures = [google_logging_metric.health_alert, google_monitoring_alert_policy.execution_failed, google_monitoring_alert_policy.missing_success]
}

run "foreign_notification_channel_is_rejected" {
  command = plan
  variables {
    enabled              = true
    notification_channel = "projects/other-project/notificationChannels/verified-fixture"
  }
  # The health policy depends on the metric, so the metric's check stops it first.
  expect_failures = [google_logging_metric.health_alert, google_monitoring_alert_policy.execution_failed, google_monitoring_alert_policy.missing_success]
}
