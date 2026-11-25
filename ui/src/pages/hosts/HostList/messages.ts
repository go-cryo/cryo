// Every string the hosts list shows (D21), mounted by HostList.vue under hosts.
import { hostMessages } from '../host'

export const messages = {
  en: {
    hosts: {
      ...hostMessages,
      list: {
        title: 'Hosts',
        add: 'Add host',
        search: 'Search hosts',
        caption: 'Repository hosts',
        loadFailed: 'Could not read the hosts.',
        count: 'One host | {n} hosts',
        emptyTitle: 'No hosts yet',
        emptyText: 'A host is the storage backend restic repositories live on: an S3 endpoint, an SFTP or REST server, or a local path.',
        noMatch: 'No host matches "{search}"',
      },
    },
  },
}
