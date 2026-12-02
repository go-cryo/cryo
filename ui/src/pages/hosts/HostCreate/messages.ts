// Every string the add-host page shows (D21), mounted by HostCreate.vue under hosts.
import { hostMessages } from '../host'

export const messages = {
  en: {
    hosts: {
      ...hostMessages,
      create: {
        title: 'Add host',
        back: 'Back to hosts',
        details: 'Host',
        nameHint: 'The name of the Kubernetes Secret: lowercase letters, digits, "-" and ".".',
        namespaceHint: 'Empty: the namespace the controller watches.',
        detected: 'Type: {kind}',
        regionPlaceholder: 'us-east-1',
        submit: 'Add host',
        created: 'Host {name} added',
        failed: 'The host was not added: {message}',
        exists: 'The host was not added: a Secret named {name} already exists in this namespace.',
      },
    },
  },
}
