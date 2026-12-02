// Every string the detail page shows, mounted by BackupJobDetail.vue under backupjobs.detail, with
// the shared job strings (backupjobs.job).
import { job } from '../messages'

export const messages = {
  en: {
    backupjobs: {
      job,
      detail: {
        back: 'Back to backup jobs',
        loadFailed: 'Could not read the backup job.',
        runNow: 'Run now',
        started: 'Started run {run}',
        triggerFailed: 'Could not start a run.',
        alreadyRunning: 'A run of this job is already in progress.',
        edit: 'Edit',
        delete: 'Delete',
        deleteConfirm: 'Delete backup job',
        deleteTitle: 'Delete {name}?',
        deleteDescription: "The schedule stops and the job's ConfigMap is deleted. Its credential Secrets, the snapshots in the repository and the finished runs stay.",
        deleted: 'Backup job {name} deleted',
        deleteFailed: 'Could not delete {name}.',
        notFound: 'This backup job does not exist',
        notFoundHint: 'It may have been deleted, or the link is wrong.',
        configuration: 'Configuration',
        source: { psql: 'PostgreSQL database', s3: 'S3 bucket', pvc: 'PVC' },
        suspendedHint: 'None: the job is suspended',
        invalidHint: 'None: the config is invalid',
        invalidConfig: 'The stored config of this job is invalid. It is not scheduled and Run now is off until the config is fixed: edit the job here or fix its ConfigMap.',
        unscheduled: 'Not scheduled: check the schedule',
        sharedGroup: "This job's runs back up into the same restic snapshot group of this repository as",
        sharedGroupAdvice: "Each run's retention prunes the snapshots of all of them. Give every backup job its own repository, or distinct database, bucket or claim names.",
        fromSettings: 'Default from Settings',
        sourceClass: 'Class of the source PVC',
        allKept: 'All',
        created: 'Created',
        runs: {
          title: 'Runs',
          loadFailed: 'Could not read the runs.',
          status: 'Status',
          started: 'Started',
          ended: 'Ended',
          notEnded: 'Still running',
          duration: 'Duration',
          name: 'Run',
          message: 'Message',
          empty: 'No runs yet',
          emptyHint: 'Run now starts one. Finished runs stay until their Jobs expire.',
        },
      },
    },
  },
}
