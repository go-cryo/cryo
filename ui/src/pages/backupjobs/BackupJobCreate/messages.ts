// Every string the create page shows, mounted by BackupJobCreate.vue under backupjobs.create, with
// the shared job strings (backupjobs.job) and the form's (backupjobs.form).
import { job } from '../messages'
import { messages as form } from '../form/messages'

export const messages = {
  en: {
    backupjobs: {
      job,
      form: form.en.backupjobs.form,
      create: {
        title: 'Add backup job',
        subtitle: 'Schedule a PostgreSQL, S3 or PVC backup into a restic repository.',
        back: 'Back to backup jobs',
        card: 'New backup job',
        nameHint: 'The name of the ConfigMap: lowercase letters, digits, "-" and ".".',
        namespaceHint: 'Empty: the namespace the controller watches.',
        typeHints: {
          psql: 'Dumps one database with pg_dump.',
          s3: "Copies the bucket's objects.",
          pvc: 'Snapshots the PVC and backs up a copy restored from the VolumeSnapshot.',
        },
        nameTaken: 'A backup job with this name exists in the namespace.',
        submit: 'Add backup job',
        created: 'Backup job {name} added',
      },
    },
  },
}
