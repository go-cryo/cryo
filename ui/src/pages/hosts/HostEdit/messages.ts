// Every string the edit-host page shows (D21), mounted by HostEdit.vue under hosts.
import { hostMessages } from '../host'

export const messages = {
  en: {
    hosts: {
      ...hostMessages,
      edit: {
        title: 'Edit {name}',
        back: 'Back to the host',
        details: 'Host',
        keep: 'The server never shows the keys: empty keeps the stored ones.',
        regionKeep: 'Empty keeps the current region.',
        saved: 'Changes to {name} saved',
        notFound: 'This host does not exist',
        notFoundHint: 'It may have been deleted, or the link is wrong.',
        backToList: 'Back to hosts',
      },
    },
  },
}
