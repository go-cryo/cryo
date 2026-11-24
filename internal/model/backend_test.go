package model

import "testing"

func TestInferBackendType(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want BackendType
	}{
		{"s3 URL", "s3:https://bucket.s3.amazonaws.com/path", BackendTypeS3},
		{"sftp URL", "sftp:user@host:/path", BackendTypeSFTP},
		{"rest URL", "rest:https://backup.example.com/path", BackendTypeREST},
		{"local path", "/var/backups/restic", BackendTypeLocal},
		{"unknown URL", "https://example.com", BackendTypeLocal},
		{"empty string", "", BackendTypeLocal},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := InferBackendType(test.url); got != test.want {
				t.Errorf("InferBackendType(%q) = %v, want %v", test.url, got, test.want)
			}
		})
	}
}
