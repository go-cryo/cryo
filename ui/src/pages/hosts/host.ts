// What the four host pages share: the backend type read from a base URL, as the server reads it
// (model.InferBackendType), and the strings that name the types and the host fields.
import type { BackendType } from '@/api/types'

/** The backend type restic reads from a repository URL; anything without a known scheme is a local path. */
export function inferHostType(baseUrl: string): BackendType {
  if (baseUrl.startsWith('s3:')) return 's3'
  if (baseUrl.startsWith('sftp:')) return 'sftp'
  if (baseUrl.startsWith('rest:')) return 'rest'
  return 'local'
}

/** Kubernetes object names (RFC 1123 subdomain), for the name field's native `pattern`. */
export const objectNamePattern = '[a-z0-9]([a-z0-9.\\-]*[a-z0-9])?'

/** Merged into each host page's messages under `hosts`. */
export const hostMessages = {
  types: { s3: 'S3', sftp: 'SFTP', rest: 'REST server', local: 'Local path' },
  fields: {
    name: 'Name',
    namespace: 'Namespace',
    type: 'Type',
    baseUrl: 'Base URL',
    awsAccessKeyId: 'Access key ID',
    awsSecretAccessKey: 'Secret access key',
    awsDefaultRegion: 'Region',
  },
  baseUrlHint: 'The type follows the scheme: s3:https://host, sftp:user{\'@\'}host:/path, rest:https://host:8000, or a local path.',
  credentials: 'S3 credentials',
}
