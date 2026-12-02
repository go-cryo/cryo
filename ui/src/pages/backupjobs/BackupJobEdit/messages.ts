// Every string the edit page shows, mounted by BackupJobEdit.vue under backupjobs.edit, with the
// shared job strings (backupjobs.job) and the form's (backupjobs.form).
import { job } from '../messages'
import { messages as form } from '../form/messages'

export const messages = {
  en: {
    backupjobs: {
      job,
      form: form.en.backupjobs.form,
      edit: {
        title: 'Edit {name}',
        subtitle: '{namespace} · {type}',
        back: 'Back to the backup job',
        card: 'Configuration',
        saved: 'Changes to {name} saved',
        notFound: 'This backup job does not exist',
        notFoundHint: 'It may have been deleted, or the link is wrong.',
        toList: 'Back to backup jobs',
        invalidConfig: 'The stored config of this job is invalid. Fix the field the error names and save:',
        unreadableConfig: "The YAML of this job's ConfigMap does not parse, so this form cannot read or save it. Fix the ConfigMap directly:",
        typeHint: 'The stored config names no type this controller runs. Choose one and fill in its block.',
      },
    },
  },
}
