package controller

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/go-cryo/cryo/internal/model"
)

// The item names the policy the worker forgets with, the defaults filled in, and keeps the stored one as it is.
func TestBackupJobItemCarriesTheEffectiveRetention(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		stored    *model.RetentionPolicy
		effective Retention
	}{
		"none":    {nil, Retention{KeepLast: 1, KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 12}},
		"partial": {&model.RetentionPolicy{KeepLast: 5}, Retention{KeepLast: 5, KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 12}},
		"full":    {&model.RetentionPolicy{KeepLast: 2, KeepDaily: 3, KeepWeekly: 4, KeepMonthly: 5}, Retention{KeepLast: 2, KeepDaily: 3, KeepWeekly: 4, KeepMonthly: 5}},
	} {
		item := toBackupJobItem(&model.BackupJob{Name: "nightly", Namespace: "ops", Retention: test.stored})
		require.Equal(t, test.effective, item.EffectiveRetention, name)
		require.Equal(t, toRetention(test.stored), item.Retention, name)
	}
}
