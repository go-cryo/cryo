package controller

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/govengers/livewire"
	"github.com/stretchr/testify/require"
)

func TestFailureMessagesAreReadable(t *testing.T) {
	t.Parallel()
	tests := []struct{ tag, parameter, want string }{
		{"required", "", "is required"},
		{"oneof", "pvc emptyDir", "must be one of pvc, emptyDir"},
		{"gte", "0", "must be at least 0"},
		{"lte", "65535", "must be at most 65535"},
		{"email", "", "is invalid"}, // a tag without its own wording never shows as the bare tag
	}
	for _, test := range tests {
		require.Equal(t, test.want, failureMessage(test.tag, test.parameter), test.tag)
	}
}

// usedRules collects the rule names of every check tag reachable from valueType.
func usedRules(valueType reflect.Type, rules map[string]bool) {
	for valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType.Kind() != reflect.Struct {
		return
	}
	for field := range valueType.Fields() {
		for rule := range strings.SplitSeq(field.Tag.Get("check"), ",") {
			name, _, _ := strings.Cut(rule, "=")
			if name != "" {
				rules[name] = true
			}
		}
		usedRules(field.Type, rules)
	}
}

// Every rule a request body of the API uses has its own wording; omitempty and omitnil only skip a value.
func TestEveryUsedRuleHasAReadableMessage(t *testing.T) {
	t.Parallel()
	registry, err := Contract()
	require.NoError(t, err)
	rules := map[string]bool{}
	for _, declaration := range registry.Declarations() {
		if mutation, ok := declaration.(*livewire.Mutation); ok && mutation.HasBody() {
			usedRules(mutation.RequestType(), rules)
		}
	}
	require.NotEmpty(t, rules)
	for rule := range rules {
		if rule == "omitempty" || rule == "omitnil" {
			continue
		}
		require.NotEqual(t, "is invalid", failureMessage(rule, "1"), "the rule %q has no wording", rule)
	}
}

func TestCheckPayloadNamesFieldsByJSONPathWithReadableMessages(t *testing.T) {
	t.Parallel()
	negative := int32(-1)
	tests := []struct {
		name   string
		body   any
		fields map[string]string
	}{
		{"valid", &CreateHostPayload{Name: "backups", BaseURL: "s3:http://storage:9000"}, nil},
		{"missing fields", &CreateHostPayload{}, map[string]string{"name": "is required", "baseUrl": "is required"}},
		{"nested blocks", &CreateBackupJobPayload{
			Name: "nightly", Type: "tape", Schedule: "0 3 * * *", RepositoryRef: "cryo/pvc",
			Retention: &Retention{KeepDaily: -1},
			Postgres:  &PostgresConfigPayload{Port: 70000, StagingVolume: "hostPath"},
			S3:        &S3ConfigPayload{CredentialsSecretRef: &S3CredentialsSecretRef{AccessKeyKey: "a", SecretKeyKey: "s"}},
		}, map[string]string{
			"type":                         "must be one of psql, s3, pvc",
			"retention.keepDaily":          "must be at least 0",
			"psql.port":                    "must be at most 65535",
			"psql.stagingVolume":           "must be one of pvc, emptyDir",
			"s3.credentialsSecretRef.name": "is required",
		}},
		{"settings", &UpdateSettingsPayload{JobTTLSeconds: &negative}, map[string]string{"jobTTLSeconds": "must be at least 0"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := checkPayload(test.body)
			if test.fields == nil {
				require.NoError(t, err)
				return
			}
			status, body := livewire.ResponseFor(err)
			require.Equal(t, http.StatusBadRequest, status)
			require.Equal(t, livewire.CodeInvalidRequest, body.Code)
			require.Equal(t, test.fields, body.Fields)
		})
	}
}
