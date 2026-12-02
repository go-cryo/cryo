package model

import "errors"

// Host is a storage backend that restic repositories live on: a base URL plus the credentials restic
// needs to reach it.
type Host struct {
	Name      string      `json:"name"`
	Namespace string      `json:"namespace"`
	Type      BackendType `json:"type"`
	BaseURL   string      `json:"baseUrl"`
	// AWSDefaultRegion is the S3 region; unlike the access keys it is not a secret.
	AWSDefaultRegion string            `json:"awsDefaultRegion,omitempty"`
	Credentials      map[string]string `json:"-"`
}

// CreateHostInput describes a new host; the AWS values are optional.
type CreateHostInput struct {
	Name               string `json:"name"`
	Namespace          string `json:"namespace"`
	BaseURL            string `json:"baseUrl"`
	AWSAccessKeyID     string `json:"awsAccessKeyId,omitempty"`
	AWSSecretAccessKey string `json:"awsSecretAccessKey,omitempty"`
	AWSDefaultRegion   string `json:"awsDefaultRegion,omitempty"`
}

// UpdateHostInput changes a host; empty values keep the current ones, ClearAWSCredentials removes the
// access key pair and ClearAWSDefaultRegion the region.
type UpdateHostInput struct {
	BaseURL               string `json:"baseUrl"`
	AWSAccessKeyID        string `json:"awsAccessKeyId,omitempty"`
	AWSSecretAccessKey    string `json:"awsSecretAccessKey,omitempty"`
	AWSDefaultRegion      string `json:"awsDefaultRegion,omitempty"`
	ClearAWSCredentials   bool   `json:"clearAwsCredentials,omitempty"`
	ClearAWSDefaultRegion bool   `json:"clearAwsDefaultRegion,omitempty"`
}

// ValidateClears refuses a field given a value and cleared at once; every problem is a *FieldError.
func (i *UpdateHostInput) ValidateClears() error {
	var problems []error
	if i.ClearAWSCredentials && (i.AWSAccessKeyID != "" || i.AWSSecretAccessKey != "") {
		problems = append(problems, &FieldError{Field: "clearAwsCredentials", Reason: clearConflictReason})
	}
	if i.ClearAWSDefaultRegion && i.AWSDefaultRegion != "" {
		problems = append(problems, &FieldError{Field: "clearAwsDefaultRegion", Reason: clearConflictReason})
	}
	return errors.Join(problems...)
}
