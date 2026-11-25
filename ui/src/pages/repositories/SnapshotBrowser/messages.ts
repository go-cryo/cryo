// repositories.snapshot strings, mounted with useI18n({ useScope: 'global', messages }). English only.
import { resticMessages } from '../repository'

export const messages = {
  en: {
    repositories: {
      restic: resticMessages,
      snapshot: {
        title: 'Snapshot {id}',
        back: 'Back to the repository',
        breadcrumb: 'Path in the snapshot',
        root: 'Root',
        up: 'Up one folder',
        search: 'Search this folder',
        caption: 'Files and folders in {path}',
        reading: 'Reading the snapshot with restic. A large snapshot takes a while.',
        loadFailed: 'Could not read the folder.',
        notFound: 'This snapshot does not exist',
        notFoundHint: 'The repository or the snapshot is gone, or the address is wrong.',
        toRepository: 'Back to the repository',
        emptyTitle: 'This folder is empty',
        emptyDescription: 'Or it is not part of this snapshot.',
        noMatchTitle: 'Nothing in this folder matches',
        noMatchDescription: 'Nothing matches "{search}".',
        folder: 'Folder',
        link: 'Link',
        columns: {
          name: 'Name',
          size: 'Size',
          mtime: 'Modified',
        },
      },
    },
  },
}
