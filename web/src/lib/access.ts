import { request, type UserInput } from './api'

export type AccessGroup = { id: number; name: string; inboundIds: number[]; memberCount: number }
export type GroupInput = Pick<AccessGroup, 'name' | 'inboundIds'>
export type CreatedUser = { id: number; name: string; subscriptionUrl: string }
export const access = {
  groups: () => request<AccessGroup[]>('GET', 'access-groups'),
  save: (id: number | undefined, input: GroupInput) =>
    id ? request<AccessGroup>('PUT', `access-groups/${id}`, input) : request<AccessGroup>('POST', 'access-groups', input),
  remove: (id: number) => request<void>('DELETE', `access-groups/${id}`),
  members: (id: number, userIds: number[], action: 'add' | 'remove') =>
    request<void>('POST', `access-groups/${id}/members`, { userIds, action }),
  createUsers: (names: string[], user: UserInput) =>
    request<CreatedUser[]>('POST', 'users/batch', { names, user }),
}
