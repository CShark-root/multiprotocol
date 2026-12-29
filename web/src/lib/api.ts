// The server injects <base href="/<secret>/">; the dev server uses /dev/.
export const basePath = (document.querySelector('base')?.getAttribute('href') ?? import.meta.env.BASE_URL).replace(
  /\/?$/,
  '/',
)

export class ApiError extends Error {
  status: number
  code: string
  field?: string

  constructor(status: number, code: string, message: string, field?: string) {
    super(message)
    this.status = status
    this.code = code
    this.field = field
  }
}

let unauthorizedHandler: (() => void) | null = null

/** Called when an authenticated request comes back 401 (session expired). */
export function onUnauthorized(fn: () => void) {
  unauthorizedHandler = fn
}

export async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const res = await fetch(basePath + 'api/' + path, {
    method,
    signal,
    // Always JSON: the server rejects other content types on writes (CSRF guard).
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: 'same-origin',
  })
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => null)
  if (!res.ok) {
    const err = data?.error
    if (res.status === 401 && !path.startsWith('auth/')) unauthorizedHandler?.()
    throw new ApiError(res.status, err?.code ?? `http_${res.status}`, err?.message ?? res.statusText, err?.field)
  }
  return data as T
}

export type Admin = { id: number; username: string }
export type DnsCheck = {
  domain: string
  type: 'A' | 'AAAA'
  results: {
    provider: 'system' | 'cloudflare' | 'google' | 'quad9'
    elapsedMs: number
    status: 'ok' | 'noRecord' | 'timeout' | 'canceled' | 'tls' | 'network' | 'unreachable' | 'refused' | 'http' | 'invalid' | 'resolver'
    answers: string[]
  }[]
}
export type AuthState = { setupRequired: boolean; migrationAvailable?: boolean; authenticated: boolean; admin?: Admin }

export type UserStatus = 'active' | 'disabled' | 'expired' | 'limited' | 'throttled'
export type ResetPeriod = 'none' | 'day' | 'week' | 'month'
export type QuotaAction = 'block' | 'throttle'

export type User = {
  id: number
  name: string
  note: string
  enabled: boolean
  status: UserStatus
  trafficLimit: number
  trafficUsed: number
  speedLimitMbps: number
  quotaAction: QuotaAction
  throttledSpeedMbps: number
  resetPeriod: ResetPeriod
  expireAt: string | null
  subToken: string
  amneziaKey: string
  subHidden: number[]
  groupIds?: number[]
  deniedInboundIds?: number[]
  createdAt: string
  updatedAt: string
}

export type UserOption = Pick<User, 'id' | 'name' | 'status'>
export type UserOverview = {
  total: number
  counts: Partial<Record<UserStatus, number>>
  expiring: (Pick<User, 'id' | 'name'> & { expireAt: string })[]
  quota: Pick<User, 'id' | 'name' | 'trafficLimit' | 'trafficUsed'>[]
}

export type UserInput = {
  name: string
  note: string
  enabled: boolean
  trafficLimit: number
  speedLimitMbps: number
  quotaAction: QuotaAction
  throttledSpeedMbps: number
  resetPeriod: ResetPeriod
  expireAt: string | null
  amneziaKey: string
  subHidden: number[]
  groupIds?: number[]
  deniedInboundIds?: number[]
}

export type OnlineEntry = { userId: number; ips: string[]; connections: number; upBps: number; downBps: number }
export type DayTraffic = { day: string; bytes: number; inMinuteWindow?: boolean }
export type MinuteTraffic = { minute: number; up: number; down: number; offset?: number }
export type TrafficSettings = { detailed: boolean }

export type Outbound = 'direct' | 'block' | 'warp' | 'ipv4' | `out:${string}` | `group:${string}`
export type ExitGroup = {
  id: string
  name: string
  members: string[]
  strategy: 'priority' | 'leastPing' | 'leastLoad' | 'roundRobin'
  fallback: 'block' | 'direct'
}
export type CustomOut = { id: string; name: string; summary: string; link?: string; server?: string } // server: "main" или id узла
export type CoreSupport = 'full' | 'partial' | 'none'
export type RoutingRule = {
  id: string
  name: string
  enabled: boolean
  match: string[]
  ports: string
  network: '' | 'tcp' | 'udp'
  protocols: string[]
  users: number[]
  outbound: Outbound
  support?: { xray: CoreSupport; hysteria: CoreSupport; singbox: CoreSupport }
}
export type RoutingPresets = {
  blockPrivate: boolean
  blockSmtp: boolean
  blockBittorrent: boolean
  blockAds: boolean
  googleIpv4: boolean
  warpServices: string[]
  countries: { code: string; outbound: Outbound }[]
}
export type WarpMode = 'off' | 'rules' | 'all'
export type RoutingSettings = {
  presets: RoutingPresets
  rules: RoutingRule[]
  warp: { mode: WarpMode; transport: 'wireguard' | 'masque'; alternate?: 'wireguard' | 'masque'; registered: boolean; warpPlus: boolean; address4?: string; address6?: string; endpoint?: string; registeredAt?: string }
  dns: {
    local?: boolean
    clientFakeIP?: boolean
    adsDNSOnly?: boolean
    listURLs?: string[]
    queryLog?: boolean
    stale?: boolean
    filter?: string
    threat?: string
    resolvers?: string[]
    allow?: string[]
    deny?: string[]
    upstream: string
    custom: string
    strategy: 'prefer4' | 'ipv4' | 'both'
    extra: { server: string; domains: string[] }[]
    disableCache?: boolean
    disableFallback?: boolean
    disableFallbackIfMatch?: boolean
    parallel?: boolean
    systemHosts?: boolean
    clientIp?: string
    hosts?: { name: string; ip: string }[]
  }
  geo: { source: 'loyalsoldier' | 'runetfreedom' | 'custom'; geoipUrl: string; geositeUrl: string; autoUpdate: boolean }
  services: string[]
  outbounds: CustomOut[]
  groups?: ExitGroup[]
  client: 'all' | 'ru-direct' | 'blocked-only'
  geoState: { lastCheck: string; lastUpdate: string; lastError: string; lastSource: string; files: { name: string; size: number; modified: string }[] }
}
export type Trace = { ip: string; country: string; warp: string; latencyMs: number }
export type RouteQuery = {
  target: string; resolved: string; network: 'tcp' | 'udp'; port: number
  core: 'xray' | 'singbox' | 'hysteria'; node: number; user: number; bitTorrent: boolean
}
export type RouteResult = {
  steps: { index: number; rule: string; exit: Outbound; reason: '' | 'geo' | 'address' | 'user' }[]
  dns: string; dnsMode: '' | 'local' | 'allow' | 'deny' | 'main' | 'extra' | 'hosts' | 'geo'
  strategy: RoutingSettings['dns']['strategy']; remoteWarp: boolean; skipped: number
}

export type DomainInfo = {
  provider: 'duckdns' | 'cloudflare'
  zoneId: string
  proxied: boolean
  wildcard: boolean
  name: string
  domain: string
  hasToken: boolean
  ipMode: 'auto' | 'custom'
  ip: string
  staging: boolean
  status: { address?: string; ipUpdatedAt: string; ipError: string; lastAttempt: string; lastError: string; progress: string }
  cert: { domain: string; wildcard: boolean; notAfter: string; issuer: string; staging: boolean; active: boolean } | null
  publicHost: string
  terms: string
}

export type DomainForm = Pick<DomainInfo, 'provider' | 'zoneId' | 'proxied' | 'wildcard' | 'name' | 'ipMode' | 'ip' | 'staging'> & { token: string; adopt: boolean }

// Клиент AmneziaWG, привязанный к пользователю панели.
export type AmneziaLink = { container: string; key: string; userId: number }
export type AmneziaClient = { name: string; id: string; key: string; created?: string; lastHandshake?: string; endpoint?: string; rxBytes: number; txBytes: number }
export type AmneziaContainer = {
  name: string
  kind: string
  image: string
  state: string
  status: string
  startedAt: string
  ports: string[]
  cpu: number
  memBytes: number
  clients: AmneziaClient[]
  note?: string
  managed: boolean
  version?: string
}

export type TelegramInfo = {
  hasToken: boolean
  chatId: number
  chatName: string
  events: string[]
  allEvents: string[]
  dailyBackup: boolean
  control: boolean
  hasBackupPassword: boolean
  lastBackup: string
  lastError: string
}

export type CoreHealth = { name: string; installed: boolean; running: boolean; version: string; message?: string }

export type Protocol = 'vless' | 'vless-sb' | 'trojan' | 'shadowsocks' | 'vmess' | 'hysteria2' | 'tuic' | 'anytls' | 'shadowtls' | 'masque' | 'masque-h2' | 'wireguard'
export type Transport = 'xhttp' | 'tcp' | 'grpc' | 'ws' | 'quic' | 'udp'

/** Client app families, by the core inside the app (see service.ClientApps). */
export type AppFamily = 'xray' | 'mihomo' | 'singbox' | 'wireguard'

/** What the wizard offers per protocol; mirrors the server's protocol registry. */
export const protocolSpecs: Record<
  Protocol,
  { transports: Transport[]; core: 'xray' | 'hysteria' | 'singbox'; network: string; apps: AppFamily[] }
> = {
  vless: { transports: ['xhttp', 'tcp', 'grpc'], core: 'xray', network: 'tcp', apps: ['xray', 'mihomo', 'singbox'] },
  // VLESS + Reality на ядре sing-box: работает во всех трёх семействах приложений.
  'vless-sb': { transports: ['tcp'], core: 'singbox', network: 'tcp', apps: ['xray', 'mihomo', 'singbox'] },
  trojan: { transports: ['tcp', 'xhttp', 'grpc'], core: 'xray', network: 'tcp', apps: ['xray', 'mihomo', 'singbox'] },
  shadowsocks: { transports: ['tcp'], core: 'xray', network: 'tcp+udp', apps: ['xray', 'mihomo', 'singbox'] },
  vmess: { transports: ['ws', 'tcp'], core: 'xray', network: 'tcp', apps: ['xray', 'mihomo', 'singbox'] },
  hysteria2: { transports: ['quic'], core: 'hysteria', network: 'udp', apps: ['xray', 'mihomo', 'singbox'] },
  wireguard: { transports: ['udp'], core: 'xray', network: 'udp', apps: ['wireguard'] },
  masque: { transports: ['quic'], core: 'xray', network: 'udp', apps: ['xray'] },
  'masque-h2': { transports: ['tcp'], core: 'xray', network: 'tcp', apps: ['xray'] },
  tuic: { transports: ['quic'], core: 'singbox', network: 'udp', apps: ['mihomo', 'singbox'] },
  anytls: { transports: ['tcp'], core: 'singbox', network: 'tcp', apps: ['mihomo', 'singbox'] },
  shadowtls: { transports: ['tcp'], core: 'singbox', network: 'tcp', apps: ['mihomo', 'singbox'] },
}
export const protocolOrder = Object.keys(protocolSpecs) as Protocol[]

export type XHTTPExpert = {
  host?: string
  headers?: Record<string, string>
  paddingBytes?: string
  paddingObfsMode?: boolean
  paddingPlacement?: string
  paddingMethod?: string
  uplinkHttpMethod?: string
  sessionPlacement?: string
  seqPlacement?: string
  uplinkDataPlacement?: string
  noSseHeader?: boolean
  noGrpcHeader?: boolean
  maxEachPostBytes?: string
  minPostsIntervalMs?: string
  maxBufferedPosts?: number
  streamUpServerSecs?: string
  xmux?: {
    maxConcurrency?: string
    maxConnections?: string
    cMaxReuseTimes?: string
    hMaxRequestTimes?: string
    hMaxReusableSecs?: string
    hKeepAlivePeriod?: number
  }
}

export type ExpertInput = {
  reality?: { xver: number; maxTimeDiff: number; minClientVer: string; maxClientVer: string; spiderX: string; shortIds: string[]; mldsa65: boolean }
  xhttp?: XHTTPExpert
  sniffing?: { enabled: boolean; destOverride: string[]; metadataOnly: boolean; routeOnly: boolean } | null
  sockopt?: { tcpFastOpen?: boolean; tcpCongestion?: string; tcpMptcp?: boolean; acceptProxyProtocol?: boolean } | null
}

export type Inbound = {
  id: number
  nodeId: number
  remark: string
  protocol: Protocol
  transport: Transport
  security: string
  network: string // tcp | udp | tcp+udp
  core: 'xray' | 'hysteria' | 'singbox'
  apps: AppFamily[]
  testKit: boolean
  wsPath?: string
  port: number
  address: string
  enabled: boolean
  serverName: string
  target?: string
  fingerprint?: string
  publicKey?: string
  shortId?: string
  xhttpPath?: string
  splitHost?: string
  splitActive?: boolean
  xhttpMode?: string
  grpcServiceName?: string
  obfs: boolean
  masquerade?: string
  upMbps?: number
  downMbps?: number
  hopPorts?: string
  hopInterval?: number
  certPin?: string
  domainCert?: boolean
  expert: ExpertInput
  createdAt: string
}

export type InboundInput = {
  remark: string
  protocol: Protocol
  transport: Transport
  port: number
  address: string
  nodeId: number // сервер: 0 — этот
  target: string
  serverName: string
  fingerprint: string
  xhttpPath: string
  splitHost?: string
  xhttpMode: string
  grpcServiceName: string
  wsPath: string
  obfs: boolean
  masquerade: string
  upMbps: number
  downMbps: number
  hopPorts: string
  hopInterval: number
  enabled: boolean
  expert: ExpertInput
}

export type InboundSuggest = {
  port: number
  targets: string[]
  masquerades: string[]
  fingerprints: string[]
  xhttpModes: string[]
  publicHost: string
}

export type SubscriptionPreviewRow = {
  legacyReality?: 'filtered' | 'kept'
  inboundId: number
  remark: string
  protocol: Protocol
  transport: Transport
  reason?: 'disabled' | 'hidden' | 'quota' | 'separate' | 'invalid'
  links: boolean
  singbox: boolean
  mihomo: boolean
}

export type UserLinks = {
  status?: UserStatus
  preview?: SubscriptionPreviewRow[]
  subscriptionUrl: string
  singboxUrl: string
  clashUrl: string
  xrayUrl: string
  overLan: boolean
  links: { inboundId: number; remark: string; protocol: Protocol; transport: Transport; apps: AppFamily[]; url: string; inSub: boolean; wireguard?: string }[]
}

export type ServerHistoryPeriod = '1h' | '6h' | '24h' | '7d' | '30d'
export type ServerHistoryBucket = {
  start: number
  count: number
  restarts: number
  cpu: number | null
  load: number | null
  memory: number | null
  disk: number | null
  rx: number | null
  tx: number | null
  uptime: number | null
}
export type ServerHistory = { from: number; end: number; step: number; buckets: ServerHistoryBucket[] }

export type SystemInfo = {
  version: string
  publicHost: string
  ipv4: string
  ipv6: string
  sync: { lastSync: string | null; lastError: string } | null
  localAgent: {
    hostname: string
    os: string
    arch: string
    agentUptimeSeconds: number
    system: {
      cpus: number
      uptimeSeconds: number
      memTotal: number
      memAvailable: number
      cpuPercent?: number | null
      load1: number
      load5: number
      load15: number
      netIface: string
      netRxBps: number
      netTxBps: number
      osName: string
      kernel: string
      swapTotal: number
      swapFree: number
      diskTotal: number
      diskFree: number
      congestion: string
      qdisc: string
      processes: number
    }
    cores: CoreHealth[]
  } | null
}

// Другой наш сервер (узел) с агентом.
export type ServerNode = {
  id: number
  name: string
  host: string
  paidUntil: string | null
  price: string
  createdAt: string
  lastSeen: string
  online: boolean
  onlinePartial?: boolean
  agentVersion?: string
  health?: NonNullable<SystemInfo['localAgent']>
  inSync: boolean
  applyError?: string
  users: number
}

export type TargetResult = {
  host: string
  ip?: string
  good: boolean
  tls13: boolean
  h2: boolean
  certOk: boolean
  rttMs: number
  error?: string
}

export type LogEntry = { id: number; ts: string; level: 'debug' | 'info' | 'warn' | 'error'; source: string; msg: string; fields?: Record<string, string> }
export type LogFilter = { source?: string; level?: string; q?: string; before?: number }
export type PanelEvent = {
  id: number
  ts: string
  type: string
  severity: 'info' | 'warning' | 'danger'
  userId?: number
  userName?: string
  message: string
  data?: Record<string, unknown>
}
export type AuditRecord = { id: number; ts: string; admin: string; action: string; targetType: string; targetId: string; diff: unknown }

const query = (params: Record<string, string | number | undefined>) => {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== '' && v !== 0) q.set(k, String(v))
  const s = q.toString()
  return s ? `?${s}` : ''
}

/** Live log stream URL (Server-Sent Events, same-origin cookie auth). */
export const logStreamUrl = (f: LogFilter) => basePath + 'api/logs/stream' + query({ source: f.source, level: f.level, q: f.q })

export type SessionInfo = { id: string; createdAt: string; expiresAt: string; ip: string; userAgent: string; current: boolean }
export type PanelSettings = { port: number; basePath: string; subPath: string; publicHost: string; decoy: '404' | 'drop' }

export const api = {
  account: {
    get: () => request<{ username: string; totpEnabled: boolean }>('GET', 'account'),
    changePassword: (current: string, next: string) => request<void>('POST', 'account/password', { current, next }),
    totpSetup: () => request<{ secret: string; uri: string }>('POST', 'account/totp/setup', {}),
    totpEnable: (secret: string, code: string, password: string) => request<void>('POST', 'account/totp/enable', { secret, code, password }),
    totpDisable: (password: string, code: string) => request<void>('POST', 'account/totp/disable', { password, code }),
    sessions: () => request<SessionInfo[]>('GET', 'account/sessions'),
    revokeSession: (id: string) => request<void>('DELETE', `account/sessions/${id}`),
    revokeOthers: () => request<{ revoked: number }>('POST', 'account/sessions/revoke-others', {}),
  },
  settings: {
    panel: () => request<{ settings: PanelSettings; pending: boolean; restartSupported: boolean }>('GET', 'settings/panel'),
    savePanel: (s: PanelSettings & { password: string }) => request<{ pending: boolean; url: string }>('PUT', 'settings/panel', s),
    restart: () => request<{ restarting: boolean }>('POST', 'settings/restart', {}),
    traffic: () => request<TrafficSettings>('GET', 'settings/traffic'),
    saveTraffic: (settings: TrafficSettings) => request<TrafficSettings>('PUT', 'settings/traffic', settings),
  },
  logs: (f: LogFilter, limit = 300) => request<LogEntry[]>('GET', 'logs' + query({ ...f, limit })),
  events: (before?: number, limit = 100) => request<PanelEvent[]>('GET', 'events' + query({ before, limit })),
  audit: (before?: number, limit = 100) => request<AuditRecord[]>('GET', 'audit' + query({ before, limit })),
  authState: () => request<AuthState>('GET', 'auth/state'),
  setup: (username: string, password: string) =>
    request<{ admin: Admin }>('POST', 'auth/setup', { username, password }),
  login: (username: string, password: string, code?: string) =>
    request<{ admin: Admin }>('POST', 'auth/login', code ? { username, password, code } : { username, password }),
  logout: () => request<void>('POST', 'auth/logout'),
  system: () => request<SystemInfo>('GET', 'system'),
  uptimeHistory: (node: number, period: ServerHistoryPeriod) =>
    request<{
      latest: number; seconds: number; restarts: number; missing: number; total: number
      events: { kind: 'gap' | 'restart'; start: number; end: number }[]
    }>('GET', 'system/history' + query({ node: String(node), period, metric: 'uptime' })),
  serverHistory: (node: number, period: ServerHistoryPeriod) =>
    request<ServerHistory>('GET', 'system/history' + query({ node: String(node), period })),
  nodes: {
    list: () => request<ServerNode[]>('GET', 'nodes'),
    create: (name: string, host: string) => request<{ node: ServerNode; command: string }>('POST', 'nodes', { name, host }),
    update: (id: number, name: string, host: string) => request<ServerNode>('PUT', `nodes/${id}`, { name, host }),
    remove: (id: number) => request<void>('DELETE', `nodes/${id}`),
    token: (id: number) => request<{ command: string }>('POST', `nodes/${id}/token`),
    restart: (id: number) => request<void>('POST', `nodes/${id}/restart`),
    updateAgent: (id: number) => request<void>('POST', `nodes/${id}/update`),
  },
  domain: {
    get: () => request<DomainInfo>('GET', 'domain'),
    save: (d: DomainForm) => request<DomainInfo>('PUT', 'domain', d),
    issue: () => request<{ started: boolean }>('POST', 'domain/issue', {}),
    remove: () => request<DomainInfo>('DELETE', 'domain'),
  },
  amnezia: {
    status: () => request<{ helper: boolean; status?: { docker: boolean; containers: AmneziaContainer[]; checkedAt: string }; links?: AmneziaLink[] }>('GET', 'amnezia'),
    logs: (name: string) => request<string[]>('GET', 'amnezia/logs?tail=300&name=' + encodeURIComponent(name)),
    addClient: (container: string, name: string, userId: number) =>
      request<{ key: string; ip: string; config: string; vpnKey: string; version: string; savedToUser: boolean }>('POST', 'amnezia/clients', { container, name, userId }),
    removeClient: (container: string, key: string) => request<void>('POST', 'amnezia/clients/remove', { container, key }),
    renameClient: (container: string, key: string, name: string) => request<void>('POST', 'amnezia/clients/rename', { container, key, name }),
    linkClient: (container: string, key: string, userId: number) => request<void>('POST', 'amnezia/clients/link', { container, key, userId }),
  },
  update: {
    status: (check: boolean) =>
      request<{ current: string; repo: string; latest: { tag: string; url: string; published: string } | null; error: string; supported: boolean; pending: boolean; log?: string[] }>(
        'GET',
        'system/update' + (check ? '?check=1' : ''),
      ),
    start: (cores: boolean) => request<{ started: boolean }>('POST', 'system/update', { cores }),
    coresAuto: () => request<CoresAuto>('GET', 'system/cores-auto'),
    saveCoresAuto: (enabled: boolean, hour: number) => request<CoresAuto>('PUT', 'system/cores-auto', { enabled, hour }),
  },
  telegram: {
    get: () => request<TelegramInfo>('GET', 'telegram'),
    save: (s: { token: string; chatId: number; chatName: string; events: string[]; dailyBackup: boolean; control: boolean; backupPassword: string }) => request<TelegramInfo>('PUT', 'telegram', s),
    findChat: (token: string) => request<{ id: number; name: string }>('POST', 'telegram/find-chat', { token }),
    test: () => request<void>('POST', 'telegram/test', {}),
    backup: () => request<void>('POST', 'telegram/backup', {}),
  },
  restoreStatus: () => request<{ enabled: boolean; status: string; at: number; totp: boolean }>('GET', 'system/restore'),
  restartCores: () => request<void>('POST', 'system/restart-cores', {}),
  reboot: (password: string) => request<{ rebooting: boolean }>('POST', 'system/reboot', { password }),
  online: async () => {
    const data = await request<OnlineEntry[] | { entries: OnlineEntry[]; partial: boolean }>('GET', 'online?status=1')
    return Array.isArray(data) ? { entries: data, partial: false } : data
  },
  routing: {
    inspectDNS: (domain: string) => request<{ domain: string; reason: string }>('POST', 'routing/dns/inspect', { domain }),
    dnsStats: () => request<{ day: { queries: number; blocked: number; hits: number; failures: number }; standby?: string[]; entries: number; staleHits: number; logging: boolean; geoRules: number; lists?: { rules: number; updated: number; error: boolean }[]; log?: { at: number; domain: string; reason: string }[]; unavailable?: boolean; active: boolean; queries: number; hits: number; blocked: number; failures: number; rules: number; filter: string; updated: number; listError: boolean; threat: string; threatRules: number; threatUpdated: number; threatError: boolean; wins: Record<string, number> }>('GET', 'routing/dns/stats'),
    exposure: (testId: string, signal: AbortSignal) =>
      request<{ testId: string; incomplete: boolean; truncated: boolean; resolvers?: { ip: string; operator: string; org: string; country: string }[] }>(
        'POST', 'routing/dns/exposure', { testId }, signal),
    checkDNS: (domain: string, type: DnsCheck['type'], signal: AbortSignal) =>
      request<DnsCheck>('POST', 'routing/dns/check', { domain, type }, signal),
    get: () => request<RoutingSettings>('GET', 'routing'),
    preview: (query: RouteQuery, draft?: RoutingSettings) =>
      request<{ saved: RouteResult; draft?: RouteResult }>('POST', 'routing/preview', {
        query,
        draft: draft && {
          presets: draft.presets, rules: draft.rules.map(({ support: _support, ...rule }) => rule),
          dns: draft.dns, warpMode: draft.warp.mode, exits: draft.outbounds.map(o => o.id).filter(Boolean),
          groups: draft.groups,
        },
      }),
    save: (s: RoutingSettings) =>
      request<RoutingSettings>('PUT', 'routing', {
        presets: s.presets,
        rules: s.rules.map(({ support: _s, ...r }) => r),
        warp: { mode: s.warp.mode },
        dns: s.dns,
        geo: s.geo,
        client: s.client,
        groups: s.groups,
        outbounds: s.outbounds.map(({ id, name, link, server }) => ({ id, name, link: link ?? '', server })),
      }),
    registerWarp: (transport: 'wireguard' | 'masque') => request<RoutingSettings>('POST', 'routing/warp', { transport }),
    warpLicense: (license: string) => request<RoutingSettings>('POST', 'routing/warp/license', { license }),
    deleteWarp: () => request<RoutingSettings>('DELETE', 'routing/warp'),
    history: () => request<{ id: string; at: string; changed: string[] }[]>('GET', 'routing/history'),
    rollback: (i: number, id: string) => request<RoutingSettings>('POST', 'routing/history/' + i + '/restore' + query({ id }), {}),
    checkOutbound: (id: string) => request<{ trace?: Trace; error?: string }>('POST', `routing/outbounds/${id}/check`, {}),
    checkWarp: () => request<{ direct: Trace; warp?: Trace; error?: string }>('POST', 'routing/warp/check', {}),
    updateGeo: () => request<{ changed: boolean }>('POST', 'routing/geo/update', {}),
    geoCountries: () => request<{ countries: { code: string; hasSite: boolean }[]; ruBlocked: boolean }>('GET', 'routing/geo/countries'),
    geoCodes: (q: string) => request<string[]>('GET', 'routing/geo/codes?q=' + encodeURIComponent(q)),
  },
  trafficByDay: (days = 30) => request<DayTraffic[]>('GET', `stats/traffic?days=${days}`),
  trafficMinutes: (day: string) => request<MinuteTraffic[]>('GET', `stats/traffic/minutes?day=${encodeURIComponent(day)}`),
  users: {
    overview: () => request<UserOverview>('GET', 'users?view=overview'),
    options: () => request<UserOption[]>('GET', 'users?view=options'),
    get: (id: number, signal: AbortSignal) => request<User>('GET', 'users/' + id, undefined, signal),
    directory: ({ signal }: { signal: AbortSignal }) =>
      request<Pick<User, 'id' | 'name' | 'groupIds'>[]>('GET', 'users?view=directory', undefined, signal),
    page: (params: { page: number; limit: number; q?: string; group?: string; status?: string }, signal: AbortSignal) =>
      request<{ items: User[]; page: number; total: number; all: number }>('GET', 'users' + query(params), undefined, signal),
    create: (input: UserInput) => request<User>('POST', 'users', input),
    setEnabled: (id: number, enabled: boolean) => request<User>('PUT', `users/${id}/enabled`, { enabled }),
    update: (id: number, input: UserInput) => request<User>('PUT', `users/${id}`, input),
    remove: (id: number) => request<void>('DELETE', `users/${id}`),
    links: (id: number) => request<UserLinks>('GET', `users/${id}/links`),
    traffic: (id: number, days = 30) => request<DayTraffic[]>('GET', `users/${id}/traffic?days=${days}`),
    trafficMinutes: (id: number, day?: string) => request<MinuteTraffic[]>('GET', `users/${id}/traffic/minutes${day ? `?day=${day}` : ''}`),
    fetches: (id: number) => request<SubFetch[]>('GET', `users/${id}/fetches`),
    devices: (id: number) => request<DeviceList>('GET', `users/${id}/devices`),
    updateDevices: (id: number, patch: { limit: number } | { id: number; trusted: boolean }) =>
      request<DeviceList>('PUT', `users/${id}/devices`, patch),
    extend: (id: number, days: number) => request<User>('POST', `users/${id}/extend`, { days }),
    resetTraffic: (id: number) => request<User>('POST', `users/${id}/reset-traffic`, {}),
  },
  inbounds: {
    list: () => request<Inbound[]>('GET', 'inbounds'),
    suggest: (protocol: Protocol) => request<InboundSuggest>('GET', `inbounds/suggest?protocol=${protocol}`),
    createTestKit: () => request<{ inbounds: number }>('POST', 'inbounds/test-kit', {}),
    scanTargets: (hosts: string[] = []) => request<TargetResult[]>('POST', 'inbounds/scan-targets', { hosts }),
    deleteTestKit: () => request<{ inbounds: number }>('DELETE', 'inbounds/test-kit'),
    create: (input: InboundInput) => request<Inbound>('POST', 'inbounds', input),
    update: (id: number, input: InboundInput) => request<Inbound>('PUT', `inbounds/${id}`, input),
    remove: (id: number) => request<void>('DELETE', `inbounds/${id}`),
  },
}

// Автообновление ядер: настройки и итог последней ночной проверки.
export type CoresAuto = {
  supported: boolean
  settings?: { enabled: boolean; hour: number; lastCheck: string; lastError?: string }
  // Часы сервера: "15:42", пояс и смещение от UTC в минутах.
  clock?: { time: string; zone: string; offset: number }
}

// Одно обновление подписки: когда, каким приложением (User-Agent), с какого IP.
type ClientInfo = { app?: string; model?: string; os?: string; core?: string; identified: boolean; compatibility?: 'filtered' | 'kept' }
type DeviceList = { limit: number; devices: (ClientInfo & { id: number; trusted: boolean; firstSeen: string; lastSeen: string })[] }
export type SubFetch = { at: string; app: string; ip: string; client: ClientInfo }

// Что подписка сообщает приложению кроме подключений.
export type SubSettings = { title: string; interval: number; announce: string; supportUrl: string }

// Оплата VPS: до какого дня и сколько стоит.
export type ServerBilling = { paidUntil: string | null; price: string }

export const extras = {
  subSettings: () => request<SubSettings>('GET', 'settings/subscription'),
  saveSubSettings: (s: SubSettings) => request<SubSettings>('PUT', 'settings/subscription', s),
  mainBilling: () => request<ServerBilling>('GET', 'system/billing'),
  saveMainBilling: (paidUntil: string, price: string) => request<ServerBilling>('PUT', 'system/billing', { paidUntil, price }),
  saveNodeBilling: (id: number, paidUntil: string, price: string) => request<ServerBilling>('PUT', `nodes/${id}/billing`, { paidUntil, price }),
}

// Версии ядер для выбора: последние стабильные релизы, рекомендуемая, закреплённая.
export type CoreVersions = {
  core: 'xray' | 'hysteria' | 'singbox'
  current: string
  pinned?: string
  latest: string
  versions: { version: string; published: string; recommended?: boolean; note?: 'realityOld' | 'realityMlkem' }[]
  error?: string
}

export const coreVersions = {
  list: () => request<{ supported: boolean; cores: CoreVersions[] }>('GET', 'system/cores/versions'),
  install: (core: string, version: string) => request<{ started: boolean }>('POST', 'system/cores/install', { core, version }),
}
