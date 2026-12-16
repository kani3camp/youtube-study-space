mock_provider "google" {}

variables {
  project_id = "test-youtube-study-space"
}

run "default_is_inert" {
  command = plan
  assert {
    condition     = length(google_logging_project_exclusion.sensitive_request_url) == 0
    error_message = "The exclusion must remain undeclared until explicitly enabled."
  }
}

run "development_declares_the_recorded_filter" {
  command = plan
  variables {
    enabled = true
  }
  assert {
    condition = (
      google_logging_project_exclusion.sensitive_request_url[0].name == "mypage-sensitive-request-url" &&
      google_logging_project_exclusion.sensitive_request_url[0].project == "test-youtube-study-space" &&
      google_logging_project_exclusion.sensitive_request_url[0].disabled == false &&
      google_logging_project_exclusion.sensitive_request_url[0].filter == "resource.type=\"cloud_run_revision\"\nresource.labels.project_id=\"test-youtube-study-space\"\nresource.labels.service_name=\"mypage-api\"\nlogName=\"projects/test-youtube-study-space/logs/run.googleapis.com%2Frequests\"\n(httpRequest.requestUrl =~ \"/api/auth/youtube/callback([?]|$)\" OR httpRequest.requestUrl =~ \"/api/[^?]*[?]\")"
    )
    error_message = "The declaration must match the recorded DEV filter exactly."
  }
}

run "production_replaces_only_the_project" {
  command = plan
  variables {
    project_id = "youtube-study-space"
    enabled    = true
  }
  assert {
    condition = (
      google_logging_project_exclusion.sensitive_request_url[0].name == "mypage-sensitive-request-url" &&
      google_logging_project_exclusion.sensitive_request_url[0].project == "youtube-study-space" &&
      google_logging_project_exclusion.sensitive_request_url[0].disabled == false &&
      google_logging_project_exclusion.sensitive_request_url[0].filter == "resource.type=\"cloud_run_revision\"\nresource.labels.project_id=\"youtube-study-space\"\nresource.labels.service_name=\"mypage-api\"\nlogName=\"projects/youtube-study-space/logs/run.googleapis.com%2Frequests\"\n(httpRequest.requestUrl =~ \"/api/auth/youtube/callback([?]|$)\" OR httpRequest.requestUrl =~ \"/api/[^?]*[?]\")"
    )
    error_message = "Production must differ from DEV only in its project."
  }
}
