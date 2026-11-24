package executor

import (
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	corev1 "k8s.io/api/core/v1"
)

func TestStagingAccessMode(t *testing.T) {
	tests := []struct {
		input     string
		want      corev1.PersistentVolumeAccessMode
		wantError bool
	}{
		{"", corev1.ReadWriteOnce, false},
		{"ReadOnlyMany", corev1.ReadOnlyMany, false},
		{"ReadWriteMany", corev1.ReadWriteMany, false},
		{"readonlymany", "", true},
	}
	for _, test := range tests {
		got, err := stagingAccessMode(&model.PVCConfig{StagingAccessMode: test.input})
		if (err != nil) != test.wantError || got != test.want {
			t.Errorf("stagingAccessMode(%q) = %q, %v; want %q, err=%v", test.input, got, err, test.want, test.wantError)
		}
	}
}
