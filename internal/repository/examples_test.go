package repository

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"testing"

	"github.com/robfig/cron/v3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
)

// examplesDirectory holds the backup job manifests the README and examples/README.md point operators to.
const examplesDirectory = "../../examples/backupjobs"

// TestBackupJobExamplesParse reads every backup job ConfigMap in examples/backupjobs with the parser the
// controller uses and checks that the credential Secret it names is in the examples with the keys the
// worker reads, so the examples cannot drift from the format.
func TestBackupJobExamplesParse(t *testing.T) {
	configMaps, secrets := readExamples(t)
	seen := map[model.BackupJobType]bool{}
	for _, configMap := range configMaps {
		if configMap.Labels[cryokubernetes.LabelBackupJobConfig] != "true" {
			t.Errorf("%s: ConfigMap lacks the label %s=true", configMap.Name, cryokubernetes.LabelBackupJobConfig)
		}
		job := toBackupJob(configMap, "")
		if job.ConfigError != "" {
			t.Errorf("%s: %s", configMap.Name, job.ConfigError)
			continue
		}
		seen[job.Type] = true
		if _, err := cron.ParseStandard(job.Schedule); err != nil {
			t.Errorf("%s: schedule %q: %v", configMap.Name, job.Schedule, err)
		}
		switch job.Type {
		case model.BackupJobTypePostgres:
			requireSecretKeys(t, secrets, configMap.Name, job.Postgres.CredentialSecretRef, "hostname", "username", "database", "password")
		case model.BackupJobTypeS3:
			if job.S3.CredentialsSecretRef == nil {
				t.Errorf("%s: s3 needs credentialsSecretRef, the worker requires the source bucket keys", configMap.Name)
				continue
			}
			reference := job.S3.CredentialsSecretRef
			requireSecretKeys(t, secrets, configMap.Name, reference.Name, reference.AccessKeyKey, reference.SecretKeyKey)
		case model.BackupJobTypePVC:
		}
	}
	for _, backupType := range []model.BackupJobType{model.BackupJobTypePostgres, model.BackupJobTypeS3, model.BackupJobTypePVC} {
		if !seen[backupType] {
			t.Errorf("no valid %s example in %s", backupType, examplesDirectory)
		}
	}
}

func requireSecretKeys(t *testing.T, secrets map[string]*corev1.Secret, job, secretName string, keys ...string) {
	t.Helper()
	if secretName == "" {
		t.Errorf("%s: names no credential Secret", job)
		return
	}
	secret, found := secrets[secretName]
	if !found {
		t.Errorf("%s: credential Secret %q is not in %s", job, secretName, examplesDirectory)
		return
	}
	for _, key := range keys {
		_, inStringData := secret.StringData[key]
		_, inData := secret.Data[key]
		if !inStringData && !inData {
			t.Errorf("%s: Secret %q lacks the key %q", job, secretName, key)
		}
	}
}

// readExamples decodes every YAML document of the examples directory into the ConfigMaps and the Secrets
// (by name) it holds.
func readExamples(t *testing.T) ([]*corev1.ConfigMap, map[string]*corev1.Secret) {
	t.Helper()
	examples := os.DirFS(examplesDirectory)
	paths, err := fs.Glob(examples, "*.yaml")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no examples in %s: %v", examplesDirectory, err)
	}
	var configMaps []*corev1.ConfigMap
	secrets := map[string]*corev1.Secret{}
	for _, path := range paths {
		for _, document := range decodeDocuments(t, examples, path) {
			var kind metav1.TypeMeta
			if err := yaml.Unmarshal(document, &kind); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			switch kind.Kind {
			case "ConfigMap":
				configMap := &corev1.ConfigMap{}
				if err := yaml.Unmarshal(document, configMap); err != nil {
					t.Fatalf("%s: %v", path, err)
				}
				configMaps = append(configMaps, configMap)
			case "Secret":
				secret := &corev1.Secret{}
				if err := yaml.Unmarshal(document, secret); err != nil {
					t.Fatalf("%s: %v", path, err)
				}
				secrets[secret.Name] = secret
			default:
				t.Fatalf("%s: unexpected kind %q", path, kind.Kind)
			}
		}
	}
	return configMaps, secrets
}

func decodeDocuments(t *testing.T, examples fs.FS, path string) [][]byte {
	t.Helper()
	content, err := fs.ReadFile(examples, path)
	if err != nil {
		t.Fatal(err)
	}
	reader := yaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(content)))
	var documents [][]byte
	for {
		document, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return documents
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		documents = append(documents, document)
	}
}
