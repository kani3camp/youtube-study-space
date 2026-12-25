# Outage alerts for MyPage: the public site does not answer, or its API keeps
# returning 5xx. Hosting and the Cloud Run Service belong to the MyPage release
# and infra/mypage-platform; alerting stays here with the notification channel.
variable "mypage_outage_alerts_enabled" {
  description = "Non-secret opt-in, set only after MyPage answers on this environment's public host."
  type        = bool
  default     = false
  nullable    = false
  validation {
    condition     = !var.mypage_outage_alerts_enabled || var.manage_primary_email
    error_message = "MyPage outage alerts require the owned primary Email channel of this environment."
  }
}

module "mypage_outage_alerts" {
  source               = "../../modules/mypage-outage-alerts"
  project_id           = var.project_id
  environment          = "development"
  region               = "asia-southeast2"
  public_host          = "test--study-space.web.app"
  enabled              = var.mypage_outage_alerts_enabled
  notification_channel = module.notification_channels.primary_email_name
}
