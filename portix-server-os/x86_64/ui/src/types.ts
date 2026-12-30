export type GatewayMode = 'host' | 'single-nic-gw' | 'dual-nic-gw';

export interface Config {
  mode: GatewayMode;
  wan_iface: string;
  lan_iface: string;
  upstream_gw: string;
  lan_ip: string;
  lan_cidr: string;
  dhcp_start: string;
  dhcp_end: string;
  dhcp_lease: string;
  global_dl_mbps: number;
  global_ul_mbps: number;
  sqm_enabled: boolean;
  quarantine_unknown: boolean;
  dns_adblock: boolean;
  dns_upstream: string[];
  syn_flood_guard: boolean;
  icmp_rate_limit: boolean;
  bogon_filter: boolean;
  wifi_inet_failover: boolean;
  app_blocks?: string[];
  safe_search?: boolean;
  auto_failover?: boolean;
  admin_mac: string;
  updated_at?: number;
}

export interface Device {
  mac: string;
  name: string;
  hostname: string;
  vendor: string;
  ip: string;
  static_ip: boolean;
  vlan_id: number;
  dl_mbps: number;
  ul_mbps: number;
  burst_mbps: number;
  qos_tier: 'high' | 'normal' | 'low' | 'bulk';
  daily_quota_mb: number;
  monthly_quota_mb: number;
  quota_action: 'throttle_1m' | 'block' | 'alert';
  blocked: boolean;
  pause_until: number;
  schedule: string;
  trusted: boolean;
  is_admin: boolean;
  online: boolean;
  live_down_mbps: number;
  live_up_mbps: number;
  daily_used_mb: number;
  monthly_used_mb: number;
  quota_state: 'ok' | 'warn' | 'throttled' | 'blocked';
  connections: number;
  last_seen: number;
}

export interface IFaceStat {
  name: string;
  role: string;
  up: boolean;
  ip: string;
  mac: string;
  speed: string;
  duplex: string;
  rx_bytes: number;
  tx_bytes: number;
  rx_err: number;
  tx_err: number;
  drops: number;
  driver: string;
  wol: boolean;
}

export interface SeriesPoint {
  ts: number;
  down_mbps: number;
  up_mbps: number;
  lat_ms: number;
}

export interface HostMetrics {
  hostname: string;
  base_os: string;
  kernel: string;
  version: string;
  uptime: string;
  cpu_model: string;
  cpu_cores: number;
  cpu_pct: number;
  cpu_mhz: number;
  temp_c: number;
  mem_total_mb: number;
  mem_used_mb: number;
  zram_mb: number;
  disk_total_gb: number;
  disk_used_gb: number;
  ac_online: boolean;
  battery_pct: number;
  battery_health: number;
  lid_policy: string;
  power_mode: string;
  screen_brightness?: number;
  primary_ip: string;
  primary_iface: string;
  down_mbps: number;
  up_mbps: number;
  latency_ms: number;
  firewall_drops: number;
  daily_total_gb: number;
}

export interface WifiProfile {
  name: string;
  ssid: string;
  priority: number;
  auto_connect: boolean;
  hidden: boolean;
  active: boolean;
  signal_pct: number;
  in_range: boolean;
}

export interface WifiScanNet {
  ssid: string;
  signal_pct: number;
  security: string;
  in_use: boolean;
  saved: boolean;
}

export interface WifiOverview {
  iface: string;
  driver: string;
  connected: string;
  signal_pct: number;
  soft_blocked: boolean;
  hard_blocked: boolean;
  inet_failover: boolean;
  saved: WifiProfile[];
  nearby: WifiScanNet[];
}

export interface ACLRule {
  id: number;
  num: number;
  chain: 'INPUT' | 'FWD';
  action: 'ALLOW' | 'DROP' | 'LIMIT';
  proto: string;
  src: string;
  dst: string;
  dst_port: string;
  vlan_spec: string;
  enabled: boolean;
  locked: boolean;
  hits: number;
  bytes: number;
  comment: string;
}

export interface VLAN {
  id: number;
  name: string;
  parent: string;
  cidr: string;
  dhcp_start: string;
  dhcp_end: string;
  isolated: boolean;
  rate_mbps: number;
  enabled: boolean;
}

export interface PortForward {
  id: number;
  name: string;
  proto: string;
  ext_port: number;
  int_ip: string;
  int_port: number;
  enabled: boolean;
}

export interface DNSRule {
  domain: string;
  action: 'block' | 'allow';
  note: string;
  enabled: boolean;
}

export interface AuditEntry {
  id: number;
  ts: number;
  category: string;
  message: string;
}

export interface Revision {
  id: number;
  ts: number;
  summary: string;
}

export interface ServiceStatus {
  name: string;
  active: boolean;
  enabled: boolean;
  description: string;
}

export interface ContainerItem {
  id: string;
  name: string;
  image: string;
  status: string;
  state: string;
  ports: string;
}

export interface SiteItem {
  domain: string;
  root: string;
  php_version: string;
  enabled: boolean;
}

export interface DBItem {
  name: string;
  engine: string;
  status?: string;
}

export interface DiskInfo {
  path: string;
  model: string;
  size_gb: number;
  transport: string;
  smart: string;
  is_boot: boolean;
}

export interface TunnelInfo {
  id: string;
  name: string;
  unit: string;
  domain: string;
  configured: boolean;
  active: boolean;
  ready: boolean;
  ready_connections: number;
  metrics_port: number;
  protocol: string;
  status: 'connected' | 'connecting' | 'stopped' | 'unconfigured';
}

export interface TunnelOverview {
  installed: boolean;
  version: string;
  tunnels: TunnelInfo[];
}

export interface HealthSummary {
  healthy: number;
  total: number;
  label: string;
}

export interface OverviewPayload {
  config: Config;
  host: HostMetrics;
  series: SeriesPoint[];
  interfaces: IFaceStat[];
  wifi: WifiOverview;
  clients: Device[];
  client_counts: { total: number; online: number; throttled: number; blocked: number };
  audit: AuditEntry[];
  tunnels?: TunnelOverview;
  health?: HealthSummary;
  pending: boolean;
  revision: number;
  revert_active: boolean;
  revert_seconds: number;
}

export interface PublicTunnelSummary {
  id: string;
  name: string;
  domain: string;
  ready: boolean;
  ready_connections: number;
  status: 'connected' | 'connecting' | 'stopped' | 'unconfigured';
  protocol: string;
}

export interface AccessURL {
  label: string;
  url: string;
  primary: boolean;
}

export interface WatchdogState {
  modem_ok: boolean;
  modem_ms: number;
  internet_ok: boolean;
  internet_ms: number;
  loss_pct: number;
  status: 'online' | 'isp_down' | 'modem_down' | 'checking';
  fail_count: number;
  failover_active: boolean;
  backup_iface: string;
  updated_at: number;
  history_ms: number[];
}

export interface PublicStatusPayload {
  hostname: string;
  base_os: string;
  kernel: string;
  version: string;
  codename?: string;
  needs_setup?: boolean;
  is_loopback?: boolean;
  access_urls?: AccessURL[];
  watchdog?: WatchdogState;
  mode: GatewayMode;
  uptime: string;
  cpu_cores: number;
  cpu_pct: number;
  cpu_mhz: number;
  temp_c: number;
  mem_total_mb: number;
  mem_used_mb: number;
  zram_mb: number;
  disk_total_gb: number;
  disk_used_gb: number;
  ac_online: boolean;
  battery_pct: number;
  lid_policy: string;
  primary_ip: string;
  primary_iface: string;
  wifi_connected: boolean;
  down_mbps: number;
  up_mbps: number;
  health: HealthSummary;
  tunnels: PublicTunnelSummary[];
  services: { name: string; active: boolean }[];
}

export interface NICCandidate {
  name: string;
  ip: string;
  cidr: string;
  gateway: string;
  mac: string;
  up: boolean;
  wireless: boolean;
  speed: string;
  driver: string;
  is_default: boolean;
  role: string;
  suggested_lan_cidr: string;
  dhcp_start: string;
  dhcp_end: string;
}

export interface GuestConfig {
  enabled: boolean;
  iface: string;
  ssid: string;
  subnet_cidr: string;
  gateway_ip: string;
  approval_mode: 'instant' | 'manual';
  default_dl_mbps: number;
  default_ul_mbps: number;
  default_quota_mb: number;
  default_mins: number;
  isolate_clients: boolean;
}

export interface GuestSession {
  id: number;
  name: string;
  reason: string;
  mac: string;
  ip: string;
  status: 'pending' | 'active' | 'denied' | 'expired' | 'kicked';
  dl_mbps: number;
  ul_mbps: number;
  quota_mb: number;
  used_bytes: number;
  created_at: number;
  expires_at: number;
  ended_at: number;
  end_reason: string;
}

export interface APCapability {
  supported: boolean;
  concurrent_sta_ap: boolean;
  iface: string;
  driver: string;
  message: string;
}

export interface AlertsConfig {
  enabled: boolean;
  discord_webhook?: string;
  has_discord: boolean;
  clear_discord?: boolean;
  telegram_token?: string;
  has_telegram: boolean;
  clear_telegram?: boolean;
  telegram_chat_id: string;
  on_isp: boolean;
  on_new_device: boolean;
  on_quota: boolean;
  on_guest: boolean;
  on_battery: boolean;
  on_tunnel: boolean;
}

export interface RemoteAccessStatus {
  warp_cidr: string;
  tunnel_connected: boolean;
  tailscale_found: boolean;
  tailscale_running: boolean;
  tailscale_ip: string;
  tailscale_auth_url: string;
  tailscale_dns_name: string;
  tailscale_subnets?: string[];
  cgnat_note: string;
}

export interface ConntrackFlow {
  proto: string;
  state: string;
  src: string;
  dst: string;
  dport: number;
  bytes: number;
}

export interface AdblockStatus {
  enabled: boolean;
  paused: boolean;
  pause_seconds: number;
  entry_count: number;
  updated_at: number;
}

export type OSKLayout = 'qwerty' | 'sym' | 'num';
