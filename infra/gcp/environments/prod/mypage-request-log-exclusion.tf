# S04: OAuth callback and query-bearing API request URLs stay out of the logs.
# The resource and its import share one switch, so the first Plan can only adopt
# the existing exclusion: if it is missing, the import fails and nothing is
# created. Enable it only after this environment's Plan and Apply roles hold
# logging.exclusions.get; until then every Core Plan would fail to read it.
variable "mypage_request_log_exclusion_enabled" {
  description = "Non-secret opt-in to adopt the existing MyPage request-log exclusion of this environment."
  type        = bool
  default     = false
  nullable    = false
}

module "mypage_request_log_exclusion" {
  source     = "../../modules/mypage-request-log-exclusion"
  project_id = var.project_id
  enabled    = var.mypage_request_log_exclusion_enabled
}

import {
  for_each = var.mypage_request_log_exclusion_enabled ? toset(["existing"]) : toset([])
  to       = module.mypage_request_log_exclusion.google_logging_project_exclusion.sensitive_request_url[0]
  id       = "projects/${var.project_id}/exclusions/mypage-sensitive-request-url"
}
