// repositories.detail strings, mounted with useI18n({ useScope: 'global', messages }). English only.
import { resticMessages } from '../repository'

export const messages = {
  en: {
    repositories: {
      restic: resticMessages,
      detail: {
        back: 'Back to repositories',
        edit: 'Edit',
        delete: 'Delete',
        deleteConfirm: 'Delete repository',
        notFound: 'This repository does not exist',
        notFoundHint: 'It may have been deleted, or the link is wrong.',
        loadFailed: 'Could not read the repository.',
        types: { s3: 'S3', sftp: 'SFTP', rest: 'REST', local: 'Local' },
        details: 'Details',
        fields: {
          type: 'Type',
          host: 'Host',
          path: 'Path',
          url: 'URL',
        },
        legacy: 'Legacy format: the repository Secret holds its own URL and credentials.',
        health: {
          title: 'Health',
          run: 'Run check',
          again: 'Check again',
          intro: 'restic check reads the whole repository index. On a large repository it takes minutes and memory, so it runs only when you start it.',
          running: 'Checking. This can take a few minutes on a large repository.',
          ok: 'Healthy',
          failed: 'Check failed',
          checkedAt: 'Checked {age}',
          error: 'The check did not finish.',
        },
        snapshots: {
          title: 'Snapshots',
          list: 'List snapshots',
          refresh: 'Refresh',
          intro: 'Snapshots are read from the repository with restic when you ask for them.',
          caption: 'Snapshots, newest first',
          readAt: 'Read {age}',
          error: 'Could not list the snapshots.',
          emptyTitle: 'No snapshots yet',
          emptyDescription: 'The repository is empty. A backup job that writes to it creates the first snapshot.',
          browse: 'Browse files',
          columns: {
            id: 'ID',
            time: 'Created',
            hostname: 'Host',
            paths: 'Paths',
            tags: 'Tags',
            size: 'Size',
          },
        },
        jobs: {
          title: 'Backup jobs',
          caption: 'Backup jobs that write to this repository',
          empty: 'No backup job writes to this repository yet. Choose it in a backup job to fill it.',
          columns: {
            name: 'Name',
            type: 'Type',
            schedule: 'Schedule',
          },
          types: { psql: 'PostgreSQL', s3: 'S3 bucket', pvc: 'PVC' },
        },
        deleteTitle: 'Delete {name}?',
        deleteDescription: 'This removes the repository Secret from Kubernetes. The restic data and every snapshot stay on the host.',
        deleteUsedBy: 'No backup job writes to it. | One backup job writes to it and fails until it gets another repository: {names}. | {n} backup jobs write to it and fail until they get another repository: {names}.',
        deleted: 'Repository {name} deleted',
      },
    },
  },
}
