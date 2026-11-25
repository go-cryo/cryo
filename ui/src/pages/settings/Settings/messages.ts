// govengers/ui SettingsPage @ 9fe8ba1
// Every string the settings page shows (D21), mounted by Settings.vue under settings.
export const messages = {
  en: {
    settings: {
      title: 'Settings',
      subtitle: 'The defaults of every backup job',
      saved: 'Settings saved',
      defaults: {
        title: 'Backup job defaults',
        storageClass: 'Staging storage class',
        storageClassHint: 'For the staging PVC of jobs that name none of their own. Empty uses the cluster\'s default storage class.',
        retention: 'Default retention',
        retentionHint: 'Prefilled as the restic forget policy of new backup jobs; existing jobs keep their own. An empty or 0 interval takes its default: last 1, daily 7, weekly 4, monthly 12.',
        retentionCleared: 'The default retention is removed on save: new backup jobs start without one. Existing jobs keep their own.',
        removeRetention: 'Remove default retention',
        keepRetention: 'Keep default retention',
        keepLast: 'Keep last',
        keepDaily: 'Keep daily',
        keepWeekly: 'Keep weekly',
        keepMonthly: 'Keep monthly',
      },
      workers: {
        ttl: 'Run history (seconds)',
        ttlHint: 'Finished worker Jobs, and with them the runs a job lists, are deleted after {duration}. 0 uses the default of 7 days.',
        deadline: 'Run deadline (seconds)',
        deadlineHint: 'A run still going after {duration}, retries included, fails and sends an alert. Jobs with their own deadline keep it.',
      },
      appearance: {
        title: 'Appearance',
        theme: 'Theme',
        themeHint: 'Kept in this browser only.',
        auto: 'Follow the system',
        light: 'Light',
        dark: 'Dark',
      },
    },
  },
}
