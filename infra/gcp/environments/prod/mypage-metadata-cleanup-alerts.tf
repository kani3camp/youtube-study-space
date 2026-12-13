# Failure, silence and health-warning alerts for the MyPage metadata cleanup
# Cloud Run Jobs. The jobs, their schedules and runtime identity belong to
# infra/mypage-platform; alerting stays here with the notification channel.
# Production selects the channel only by adopting the existing one, and the
# normal controller applies that adoption alone, so enabling these alerts is a
# later change after the adoption's post-apply no-op.
variable "mypage_metadata_cleanup_alerts_enabled" {
  description = "Non-secret opt-in, set only after the first successful cleanup run in this environment."
  type        = bool
  default     = false
  nullable    = false
  validation {
    condition     = !var.mypage_metadata_cleanup_alerts_enabled || var.manage_primary_email
    error_message = "Metadata cleanup alerts require the owned primary Email channel of this environment."
  }
}

module "mypage_metadata_cleanup_alerts" {
  source               = "../../modules/mypage-metadata-cleanup-alerts"
  project_id           = var.project_id
  environment          = "production"
  region               = "asia-northeast2"
  enabled              = var.mypage_metadata_cleanup_alerts_enabled
  notification_channel = module.notification_channels.primary_email_name
}
