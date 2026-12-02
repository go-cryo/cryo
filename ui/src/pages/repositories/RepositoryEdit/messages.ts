// repositories.edit strings, mounted with useI18n({ useScope: 'global', messages }). English only.
export const messages = {
  en: {
    repositories: {
      edit: {
        title: 'Edit {name}',
        fallbackTitle: 'Edit repository',
        back: 'Back to the repository',
        card: 'Repository',
        saved: 'Changes to {name} saved',
        notFound: 'This repository does not exist',
        notFoundHint: 'It was deleted, or the address is wrong.',
        toList: 'Repositories',
        hostsFailed: 'Could not read the hosts.',
        legacy: 'This repository is in the legacy format: its Secret holds its own URL and credentials. Choosing a host and a path moves it onto that host.',
        keep: 'Nothing can be cleared here: an empty field keeps its current value.',
        fields: {
          host: 'Host',
          hostPlaceholder: 'Choose a host',
          path: 'Path',
          url: 'Resulting URL: {url}',
          resticPassword: 'Restic password',
          resticPasswordHint: 'Empty keeps the current password. A new one must be the repository\'s real password: this changes the Secret, not the repository.',
        },
      },
    },
  },
}
