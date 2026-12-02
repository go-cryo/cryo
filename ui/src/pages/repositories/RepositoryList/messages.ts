// repositories.list strings, mounted with useI18n({ useScope: 'global', messages }). English only.
export const messages = {
  en: {
    repositories: {
      list: {
        title: 'Repositories',
        count: 'One repository | {n} repositories',
        add: 'Add repository',
        search: 'Search repositories',
        searchPlaceholder: 'Name, namespace, host or URL',
        caption: 'Restic repositories',
        loadFailed: 'Could not read the repositories.',
        emptyTitle: 'No repositories yet',
        emptyDescription: 'A repository is a restic repository at a path on a host. Backup jobs write their snapshots into one.',
        noMatch: 'No repository matches "{search}"',
        legacy: 'own URL',
        initializationFailed: 'Initialization failed',
        types: { s3: 'S3', sftp: 'SFTP', rest: 'REST', local: 'Local' },
        columns: {
          name: 'Name',
          namespace: 'Namespace',
          type: 'Type',
          host: 'Host',
          url: 'URL',
        },
      },
    },
  },
}
