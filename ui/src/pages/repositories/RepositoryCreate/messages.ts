// repositories.create strings, mounted with useI18n({ useScope: 'global', messages }). English only.
export const messages = {
  en: {
    repositories: {
      create: {
        title: 'Add repository',
        back: 'Back to repositories',
        card: 'Repository',
        submit: 'Add repository',
        created: 'Repository {name} added; the controller initializes it',
        hostsFailed: 'Could not read the hosts.',
        noHosts: 'A repository lives on a host, and there is none yet.',
        addHost: 'Add host',
        conflict: 'A repository with this name already exists in this namespace.',
        fields: {
          name: 'Name',
          nameHint: 'The name of the Kubernetes Secret: lowercase letters, digits, "-" and ".".',
          namespace: 'Namespace',
          namespaceHint: 'Empty: the namespace the controller runs in.',
          host: 'Host',
          hostPlaceholder: 'Choose a host',
          path: 'Path',
          pathHint: 'The path below the host\'s base URL, for example {example}.',
          url: 'Resulting URL: {url}',
          resticPassword: 'Restic password',
          resticPasswordHint: 'Encrypts the repository. Keep a copy: without it the snapshots cannot be read.',
        },
        examples: { s3: 'my-bucket/daily', sftp: '/srv/restic/daily', rest: '/daily', local: 'daily' },
      },
    },
  },
}
