package main

import (
	"errors"
	"fmt"
	"strings"
)

const (
	developmentEnvironment = "development"
	productionEnvironment  = "production"
)

type gcsAuditTarget struct {
	Environment string `json:"environment"`
	ProjectID   string `json:"project_id"`
	BucketName  string `json:"bucket_name"`
}

func buildGCSAuditTarget(
	environment string,
	expectedProjectID string,
	actualProjectID string,
	expectedBucketName string,
	configuredBucketName string,
) (gcsAuditTarget, error) {
	environment = strings.TrimSpace(environment)
	expectedProjectID = strings.TrimSpace(expectedProjectID)
	actualProjectID = strings.TrimSpace(actualProjectID)
	expectedBucketName = strings.TrimSpace(expectedBucketName)
	configuredBucketName = strings.TrimSpace(configuredBucketName)

	if environment != developmentEnvironment && environment != productionEnvironment {
		return gcsAuditTarget{}, fmt.Errorf(
			"environment must be %q or %q: %q",
			developmentEnvironment,
			productionEnvironment,
			environment,
		)
	}
	if expectedProjectID == "" {
		return gcsAuditTarget{}, errors.New("expected GCP project ID is required")
	}
	if actualProjectID == "" {
		return gcsAuditTarget{}, errors.New("credential GCP project ID is empty")
	}
	if expectedProjectID != actualProjectID {
		return gcsAuditTarget{}, fmt.Errorf(
			"GCP project mismatch: expected=%q credential=%q; refusing to inspect",
			expectedProjectID,
			actualProjectID,
		)
	}
	if expectedBucketName == "" {
		return gcsAuditTarget{}, errors.New("expected GCS bucket name is required")
	}
	if configuredBucketName == "" {
		return gcsAuditTarget{}, errors.New("configured GCS bucket name is empty")
	}
	if expectedBucketName != configuredBucketName {
		return gcsAuditTarget{}, fmt.Errorf(
			"GCS bucket mismatch: expected=%q configured=%q; refusing to inspect",
			expectedBucketName,
			configuredBucketName,
		)
	}

	return gcsAuditTarget{
		Environment: environment,
		ProjectID:   actualProjectID,
		BucketName:  configuredBucketName,
	}, nil
}
