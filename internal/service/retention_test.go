package service

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	corev1 "k8s.io/api/core/v1"
)

// retentionEnvironmentBefore is retentionEnvironment as v0.5.3 and v1 before the effective policy had it:
// only the intervals above zero, the worker script fills in the rest.
func retentionEnvironmentBefore(retention *model.RetentionPolicy) []corev1.EnvVar {
	if retention == nil {
		return nil
	}
	var environment []corev1.EnvVar
	for name, value := range map[string]int{
		"KEEP_LAST": retention.KeepLast, "KEEP_DAILY": retention.KeepDaily, "KEEP_WEEKLY": retention.KeepWeekly, "KEEP_MONTHLY": retention.KeepMonthly,
	} {
		if value > 0 {
			environment = append(environment, corev1.EnvVar{Name: name, Value: strconv.Itoa(value)})
		}
	}
	return environment
}

// scriptDefault matches a worker script's forget argument, such as --keep-last ${KEEP_LAST:-1}.
var scriptDefault = regexp.MustCompile(`--keep-[a-z]+ \$\{(KEEP_[A-Z]+):-(\d+)\}`)

// workerScriptDefaults reads the KEEP_* defaults of every worker script and requires them to agree.
func workerScriptDefaults(t *testing.T) map[string]string {
	t.Helper()
	scripts, err := filepath.Glob("../../hack/backup/restic-*.sh")
	if err != nil || len(scripts) != 3 {
		t.Fatalf("worker scripts %v (%v), want psql, s3 and pvc", scripts, err)
	}
	var defaults map[string]string
	for _, script := range scripts {
		text, err := os.ReadFile(filepath.Clean(script))
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]string{}
		for _, match := range scriptDefault.FindAllStringSubmatch(string(text), -1) {
			found[match[1]] = match[2]
		}
		if len(found) != 4 {
			t.Fatalf("%s forgets with %v, want the four KEEP_* defaults", script, found)
		}
		if defaults != nil && !maps.Equal(defaults, found) {
			t.Fatalf("%s defaults %v differ from %v", script, found, defaults)
		}
		defaults = found
	}
	return defaults
}

// forgetPolicy is what a worker script passes restic forget: each variable when set and not empty, else
// the script's default (the shell's ${VAR:-default}).
func forgetPolicy(environment []corev1.EnvVar, defaults map[string]string) map[string]string {
	policy := maps.Clone(defaults)
	for _, variable := range environment {
		if _, known := policy[variable.Name]; known && variable.Value != "" {
			policy[variable.Name] = variable.Value
		}
	}
	return policy
}

func TestDefaultRetentionIsTheWorkerScriptsDefault(t *testing.T) {
	defaults := workerScriptDefaults(t)
	want := map[string]string{
		"KEEP_LAST":    strconv.Itoa(model.DefaultRetention.KeepLast),
		"KEEP_DAILY":   strconv.Itoa(model.DefaultRetention.KeepDaily),
		"KEEP_WEEKLY":  strconv.Itoa(model.DefaultRetention.KeepWeekly),
		"KEEP_MONTHLY": strconv.Itoa(model.DefaultRetention.KeepMonthly),
	}
	if !maps.Equal(defaults, want) {
		t.Errorf("worker scripts default to %v, model.DefaultRetention is %v", defaults, want)
	}
}

// The worker forgets with the same policy as before the controller passed every interval, for no, a
// partial and a full retention; only now the controller, not the script, decides it.
func TestRetentionEnvironmentKeepsTheForgetPolicyOfBefore(t *testing.T) {
	defaults := workerScriptDefaults(t)
	for name, retention := range map[string]*model.RetentionPolicy{
		"none":         nil,
		"empty":        {},
		"keepLast":     {KeepLast: 5},
		"daily+yearly": {KeepDaily: 3, KeepMonthly: 24},
		"full":         {KeepLast: 2, KeepDaily: 3, KeepWeekly: 5, KeepMonthly: 6},
	} {
		t.Run(name, func(t *testing.T) {
			environment := retentionEnvironment(retention)
			before := forgetPolicy(retentionEnvironmentBefore(retention), defaults)
			if now := forgetPolicy(environment, defaults); !maps.Equal(now, before) {
				t.Errorf("forget policy %v, before %v", now, before)
			}
			if len(environment) != 4 {
				t.Errorf("environment %v, want all four KEEP_* so the image's defaults never apply", environment)
			}
		})
	}
}
