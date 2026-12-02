// govengers/ui Dashboard @ 9fe8ba1
// Every string the overview shows (D21), mounted by Dashboard.vue under home.dashboard.
export const messages = {
  en: {
    home: {
      dashboard: {
        title: 'Overview',
        subtitle: 'The state of every backup job',
        failed: 'The backup jobs could not be loaded.',
        tiles: {
          jobs: 'Backup jobs',
          suspended: '{n} suspended',
          invalid: '{n} with an invalid config',
          warned: '{n} with a warning',
          failing: 'Last run failed',
          failingState: 'Jobs whose last run failed',
          running: 'Running now',
          nextRun: 'Next run',
          none: 'None scheduled',
        },
        table: {
          title: 'Last run per job',
          all: 'All backup jobs',
          caption: 'Every backup job with its last and next run, failed runs first',
          job: 'Job',
          type: 'Type',
          lastRun: 'Last run',
          when: 'When',
          nextRun: 'Next run',
          noRun: 'No run yet',
          suspended: 'Suspended',
          invalid: 'Invalid config',
          empty: 'No backup jobs yet',
          emptyHint: 'A backup job dumps a PostgreSQL database, an S3 bucket or a PVC into a restic repository on a schedule.',
          add: 'Add backup job',
        },
        warnings: { shared_snapshot_group: 'Shared snapshot group', other: 'Warning' },
        type: { psql: 'PostgreSQL', s3: 'S3 bucket', pvc: 'PVC' },
        status: { Running: 'Running', Succeeded: 'Succeeded', Failed: 'Failed' },
      },
    },
  },
}
