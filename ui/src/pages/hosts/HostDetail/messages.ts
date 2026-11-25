// Every string the host detail page shows (D21), mounted by HostDetail.vue under hosts.
import { hostMessages } from '../host'

export const messages = {
  en: {
    hosts: {
      ...hostMessages,
      detail: {
        title: 'Host',
        back: 'Back to hosts',
        edit: 'Edit',
        delete: 'Delete',
        deleteConfirm: 'Delete host',
        details: 'Details',
        loadFailed: 'Could not read the host.',
        repositories: 'Repositories on this host',
        repositoriesEmpty: 'No repository uses this host yet.',
        repositoriesFailed: 'Could not read the repositories that use this host.',
        addRepository: 'Add repository',
        path: 'Path',
        deleteTitle: 'Delete {name}?',
        deleteDescription: 'The host Secret {id} is removed. Its credentials are gone with it; the data on the backend stays.',
        blockedTitle: '{name} is in use',
        blockedDescription: 'No repository uses this host | One repository uses this host. Delete it or move it to another host first. | {n} repositories use this host. Delete them or move them to another host first.',
        blockedUnlisted: 'A repository still references this host. It may not show here yet; reload to see it.',
        deleted: 'Host {name} deleted',
        deleteFailed: 'Could not delete {name}.',
        notFound: 'This host does not exist',
        notFoundHint: 'It may have been deleted, or the link is wrong.',
      },
    },
  },
}
