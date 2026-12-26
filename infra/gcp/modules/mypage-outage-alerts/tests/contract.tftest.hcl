mock_provider "google" {}

variables {
  project_id  = "outage-test-dev"
  environment = "development"
  region      = "asia-southeast2"
  public_host = "outage-test.example"
}

run "default_is_inert" {
  command = plan
  variables {
    notification_channel = "projects/outage-test-dev/notificationChannels/verified-fixture"
  }
  assert {
    condition = (length(google_monitoring_uptime_check_config.public) == 0 && length(google_monitoring_alert_policy.unreachable) == 0 &&
    length(google_monitoring_alert_policy.api_errors) == 0 && length(output.policy_names) == 0)
    error_message = "The check and alerts must stay absent until explicitly enabled."
  }
}

run "enabled_alerts_notify_the_owned_channel" {
  command = plan
  variables {
    enabled              = true
    notification_channel = "projects/outage-test-dev/notificationChannels/verified-fixture"
  }
  override_resource {
    target          = google_monitoring_uptime_check_config.public[0]
    override_during = plan
    values = {
      uptime_check_id = "public-status-fixture"
    }
  }
  assert {
    condition = alltrue([
      for policy in concat(google_monitoring_alert_policy.unreachable, google_monitoring_alert_policy.api_errors) :
      policy.enabled && policy.combiner == "OR" && startswith(policy.display_name, "[development] ") && length(policy.conditions) == 1 &&
      nonsensitive(policy.notification_channels) == tolist(["projects/outage-test-dev/notificationChannels/verified-fixture"])
    ]) && length(output.policy_names) == 2
    error_message = "Every enabled alert notifies only the owned channel with one condition."
  }
  assert {
    condition = alltrue([
      for resource in concat(google_monitoring_uptime_check_config.public, google_monitoring_alert_policy.unreachable, google_monitoring_alert_policy.api_errors) :
      length(resource.user_labels) > 0
    ])
    error_message = "User labels stay non-empty; an empty map reads back as null after create and as {} later, which the normal Plan path rejects as refresh drift."
  }
  assert {
    condition = (google_monitoring_uptime_check_config.public[0].monitored_resource[0].labels == tomap({ project_id = "outage-test-dev", host = "outage-test.example" }) &&
      google_monitoring_uptime_check_config.public[0].http_check[0].use_ssl && google_monitoring_uptime_check_config.public[0].http_check[0].validate_ssl &&
    google_monitoring_uptime_check_config.public[0].http_check[0].path == "/api/public/mypage-status")
    error_message = "The check reads the public status over verified HTTPS on the public host."
  }
  assert {
    condition     = strcontains(google_monitoring_alert_policy.unreachable[0].conditions[0].condition_threshold[0].filter, "metric.labels.check_id = \"public-status-fixture\"")
    error_message = "The unreachable alert reads only this check."
  }
  assert {
    condition     = google_monitoring_alert_policy.api_errors[0].conditions[0].condition_threshold[0].filter == "metric.type = \"run.googleapis.com/request_count\" AND resource.type = \"cloud_run_revision\" AND resource.labels.service_name = \"mypage-api\" AND resource.labels.location = \"asia-southeast2\" AND metric.labels.response_code_class = \"5xx\""
    error_message = "API errors count only 5xx responses of mypage-api in the environment's region."
  }
}

run "run_app_host_is_rejected" {
  command = plan
  variables {
    public_host = "mypage-api-fixture.a.run.app"
  }
  expect_failures = [var.public_host]
}

run "missing_notification_channel_is_rejected" {
  command = plan
  variables {
    enabled = true
  }
  # The unreachable policy depends on the check, so the check's precondition stops it first.
  expect_failures = [google_monitoring_uptime_check_config.public, google_monitoring_alert_policy.api_errors]
}

run "foreign_notification_channel_is_rejected" {
  command = plan
  variables {
    enabled              = true
    notification_channel = "projects/other-project/notificationChannels/verified-fixture"
  }
  # The unreachable policy depends on the check, so the check's precondition stops it first.
  expect_failures = [google_monitoring_uptime_check_config.public, google_monitoring_alert_policy.api_errors]
}
