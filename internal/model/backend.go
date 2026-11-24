package model

import "strings"

// BackendType is the restic backend a host or repository URL points at, read from the URL scheme.
type BackendType string

const (
	BackendTypeS3    BackendType = "s3"
	BackendTypeLocal BackendType = "local"
	BackendTypeSFTP  BackendType = "sftp"
	BackendTypeREST  BackendType = "rest"
)

// InferBackendType reads the backend from a restic repository URL; a URL without a known scheme is a
// local path.
func InferBackendType(url string) BackendType {
	switch {
	case strings.HasPrefix(url, "s3:"):
		return BackendTypeS3
	case strings.HasPrefix(url, "sftp:"):
		return BackendTypeSFTP
	case strings.HasPrefix(url, "rest:"):
		return BackendTypeREST
	default:
		return BackendTypeLocal
	}
}
