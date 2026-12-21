# Only provider mocks. Apply seeds test state; it never accesses a cloud project.
# scripts/check-secret-rotation-native.py feeds both Plans to the Plan contract.
mock_provider "google" {
  mock_resource "google_cloud_run_v2_service" {
    defaults = {
      generation              = "7"
      observed_generation     = "7"
      update_time             = "2026-10-23T00:00:00Z"
      latest_ready_revision   = "mypage-api-before"
      latest_created_revision = "mypage-api-before"
      reconciling             = false
      terminal_condition = [{
        state = "CONDITION_SUCCEEDED"
      }]
      traffic_statuses = [{
        type     = "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST"
        percent  = 100
        revision = "mypage-api-before"
        tag      = ""
      }]
    }
  }
}

variables {
  runtime_settings = jsondecode(file("tests/runtime-settings.fixture.json"))
}

run "seed_current_versions" {
  command = apply
}

# The owner adds new Secret versions and changes only the pinned version numbers.
run "rotate_oauth_client_versions" {
  command = plan
  variables {
    runtime_settings = merge(jsondecode(file("tests/runtime-settings.fixture.json")), {
      oauth_client_id_version     = "7"
      oauth_client_secret_version = "8"
    })
  }
}

run "seed_rotated_versions" {
  command = apply
  variables {
    runtime_settings = merge(jsondecode(file("tests/runtime-settings.fixture.json")), {
      oauth_client_id_version     = "7"
      oauth_client_secret_version = "8"
    })
  }
}

# Rolling back writes the previous version numbers through the same path.
run "roll_back_oauth_client_versions" {
  command = plan
}
