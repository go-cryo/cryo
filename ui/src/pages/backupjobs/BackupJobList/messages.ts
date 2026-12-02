// Every string the list page shows, mounted by BackupJobList.vue under backupjobs.list, with the
// shared job strings (backupjobs.job).
import { job } from '../messages'

export const messages = {
  en: {
    backupjobs: {
      job,
      list: {
        title: 'Backup Jobs',
        subtitle: 'No backup job | One backup job | {n} backup jobs',
        add: 'Add backup job',
        loadFailed: 'Could not read the backup jobs.',
        searchLabel: 'Search backup jobs',
        searchPlaceholder: 'Search backup jobs',
        empty: 'No backup jobs yet',
        emptyHint: 'A backup job copies a PostgreSQL database, an S3 bucket or a PVC into a restic repository on a schedule.',
        noMatch: 'No backup job matches "{search}"',
        unscheduled: 'Not scheduled',
        never: 'Never run',
        sharedWith: 'with {jobs}',
      },
    },
  },
}
