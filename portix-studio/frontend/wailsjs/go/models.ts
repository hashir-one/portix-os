export namespace adb {
	
	export class DeviceInfo {
	    found: boolean;
	    serial?: string;
	    state: string;
	    model?: string;
	    device?: string;
	    bootloader?: string;
	    android_version?: string;
	    oem_unlock_allowed?: string;
	    supported: boolean;
	    battery_pct: number;
	    data_mounted: boolean;
	    data_encrypted: boolean;
	    data_free_mb: number;
	    portix_url?: string;
	    notes?: string;
	
	    static createFrom(source: any = {}) {
	        return new DeviceInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.found = source["found"];
	        this.serial = source["serial"];
	        this.state = source["state"];
	        this.model = source["model"];
	        this.device = source["device"];
	        this.bootloader = source["bootloader"];
	        this.android_version = source["android_version"];
	        this.oem_unlock_allowed = source["oem_unlock_allowed"];
	        this.supported = source["supported"];
	        this.battery_pct = source["battery_pct"];
	        this.data_mounted = source["data_mounted"];
	        this.data_encrypted = source["data_encrypted"];
	        this.data_free_mb = source["data_free_mb"];
	        this.portix_url = source["portix_url"];
	        this.notes = source["notes"];
	    }
	}

}

export namespace backup {
	
	export class Snapshot {
	    name: string;
	    path: string;
	    created_at: string;
	    total_bytes: number;
	    files: string[];
	    has_sha256: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Snapshot(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.path = source["path"];
	        this.created_at = source["created_at"];
	        this.total_bytes = source["total_bytes"];
	        this.files = source["files"];
	        this.has_sha256 = source["has_sha256"];
	    }
	}

}

export namespace main {
	
	export class Settings {
	    catalog_url: string;
	    verify_sha256: boolean;
	    auto_check_updates: boolean;
	    cache_dir: string;
	    backup_dir: string;
	
	    static createFrom(source: any = {}) {
	        return new Settings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.catalog_url = source["catalog_url"];
	        this.verify_sha256 = source["verify_sha256"];
	        this.auto_check_updates = source["auto_check_updates"];
	        this.cache_dir = source["cache_dir"];
	        this.backup_dir = source["backup_dir"];
	    }
	}

}

export namespace registry {
	
	export class TWRPConfig {
	    filename: string;
	    url: string;
	    referer?: string;
	    sha256?: string;
	    download_mode_vid?: string;
	    download_mode_pid?: string;
	    recovery_partition?: string;
	
	    static createFrom(source: any = {}) {
	        return new TWRPConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.filename = source["filename"];
	        this.url = source["url"];
	        this.referer = source["referer"];
	        this.sha256 = source["sha256"];
	        this.download_mode_vid = source["download_mode_vid"];
	        this.download_mode_pid = source["download_mode_pid"];
	        this.recovery_partition = source["recovery_partition"];
	    }
	}
	export class PartitionMap {
	    efs?: string;
	    boot?: string;
	    recovery?: string;
	    system?: string;
	    userdata?: string;
	
	    static createFrom(source: any = {}) {
	        return new PartitionMap(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.efs = source["efs"];
	        this.boot = source["boot"];
	        this.recovery = source["recovery"];
	        this.system = source["system"];
	        this.userdata = source["userdata"];
	    }
	}
	export class DeviceProfile {
	    id: string;
	    name: string;
	    subtitle?: string;
	    category: string;
	    status: string;
	    folder?: string;
	    repo?: string;
	    tag_prefixes?: string[];
	    asset_glob?: string;
	    portable_asset_glob?: string;
	    checksum_asset?: string;
	    flash_method: string;
	    matchers?: string[];
	    exclude_matchers?: string[];
	    min_data_mb?: number;
	    min_battery_pct?: number;
	    min_disk_gb?: number;
	    partitions?: PartitionMap;
	    rescue_url?: string;
	    twrp?: TWRPConfig;
	    notes?: string;
	    custom?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new DeviceProfile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.subtitle = source["subtitle"];
	        this.category = source["category"];
	        this.status = source["status"];
	        this.folder = source["folder"];
	        this.repo = source["repo"];
	        this.tag_prefixes = source["tag_prefixes"];
	        this.asset_glob = source["asset_glob"];
	        this.portable_asset_glob = source["portable_asset_glob"];
	        this.checksum_asset = source["checksum_asset"];
	        this.flash_method = source["flash_method"];
	        this.matchers = source["matchers"];
	        this.exclude_matchers = source["exclude_matchers"];
	        this.min_data_mb = source["min_data_mb"];
	        this.min_battery_pct = source["min_battery_pct"];
	        this.min_disk_gb = source["min_disk_gb"];
	        this.partitions = this.convertValues(source["partitions"], PartitionMap);
	        this.rescue_url = source["rescue_url"];
	        this.twrp = this.convertValues(source["twrp"], TWRPConfig);
	        this.notes = source["notes"];
	        this.custom = source["custom"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	

}

export namespace release {
	
	export class ReleaseAsset {
	    name: string;
	    size: number;
	    browser_download_url: string;
	    cached?: boolean;
	    cached_path?: string;
	
	    static createFrom(source: any = {}) {
	        return new ReleaseAsset(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.size = source["size"];
	        this.browser_download_url = source["browser_download_url"];
	        this.cached = source["cached"];
	        this.cached_path = source["cached_path"];
	    }
	}
	export class ReleaseInfo {
	    tag_name: string;
	    name: string;
	    html_url: string;
	    published_at: string;
	    prerelease: boolean;
	    draft: boolean;
	    assets: ReleaseAsset[];
	    sums_asset?: ReleaseAsset;
	    matched_asset?: ReleaseAsset;
	    portable_asset?: ReleaseAsset;
	
	    static createFrom(source: any = {}) {
	        return new ReleaseInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.tag_name = source["tag_name"];
	        this.name = source["name"];
	        this.html_url = source["html_url"];
	        this.published_at = source["published_at"];
	        this.prerelease = source["prerelease"];
	        this.draft = source["draft"];
	        this.assets = this.convertValues(source["assets"], ReleaseAsset);
	        this.sums_asset = this.convertValues(source["sums_asset"], ReleaseAsset);
	        this.matched_asset = this.convertValues(source["matched_asset"], ReleaseAsset);
	        this.portable_asset = this.convertValues(source["portable_asset"], ReleaseAsset);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace samsung {
	
	export class DownloadModeStatus {
	    found: boolean;
	    instance_id?: string;
	    friendly_name?: string;
	    driver_service?: string;
	    driver_kind: string;
	    heimdall_ready: boolean;
	    heimdall_path?: string;
	    notes?: string;
	
	    static createFrom(source: any = {}) {
	        return new DownloadModeStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.found = source["found"];
	        this.instance_id = source["instance_id"];
	        this.friendly_name = source["friendly_name"];
	        this.driver_service = source["driver_service"];
	        this.driver_kind = source["driver_kind"];
	        this.heimdall_ready = source["heimdall_ready"];
	        this.heimdall_path = source["heimdall_path"];
	        this.notes = source["notes"];
	    }
	}

}

export namespace usb {
	
	export class BurnRequest {
	    disk_number: number;
	    expected_unique_id: string;
	    expected_size: number;
	    image_path: string;
	    expected_sha256?: string;
	    mode: string;
	    scheme: string;
	    clear_mbr_gpt: boolean;
	    old_bios_quirk: boolean;
	    verify_sha256: boolean;
	    quick_bad_block: boolean;
	    eject_after: boolean;
	    seed_hostname?: string;
	    seed_wifi_ssid?: string;
	    seed_wifi_psk?: string;
	
	    static createFrom(source: any = {}) {
	        return new BurnRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.disk_number = source["disk_number"];
	        this.expected_unique_id = source["expected_unique_id"];
	        this.expected_size = source["expected_size"];
	        this.image_path = source["image_path"];
	        this.expected_sha256 = source["expected_sha256"];
	        this.mode = source["mode"];
	        this.scheme = source["scheme"];
	        this.clear_mbr_gpt = source["clear_mbr_gpt"];
	        this.old_bios_quirk = source["old_bios_quirk"];
	        this.verify_sha256 = source["verify_sha256"];
	        this.quick_bad_block = source["quick_bad_block"];
	        this.eject_after = source["eject_after"];
	        this.seed_hostname = source["seed_hostname"];
	        this.seed_wifi_ssid = source["seed_wifi_ssid"];
	        this.seed_wifi_psk = source["seed_wifi_psk"];
	    }
	}
	export class DiskInfo {
	    number: number;
	    friendly_name: string;
	    serial_number?: string;
	    unique_id?: string;
	    bus_type: string;
	    size_bytes: number;
	    sector_size: number;
	    is_boot: boolean;
	    is_system: boolean;
	    is_read_only: boolean;
	    is_offline: boolean;
	    drive_letters?: string[];
	    partition_style?: string;
	    allowed: boolean;
	    block_reason?: string;
	
	    static createFrom(source: any = {}) {
	        return new DiskInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.number = source["number"];
	        this.friendly_name = source["friendly_name"];
	        this.serial_number = source["serial_number"];
	        this.unique_id = source["unique_id"];
	        this.bus_type = source["bus_type"];
	        this.size_bytes = source["size_bytes"];
	        this.sector_size = source["sector_size"];
	        this.is_boot = source["is_boot"];
	        this.is_system = source["is_system"];
	        this.is_read_only = source["is_read_only"];
	        this.is_offline = source["is_offline"];
	        this.drive_letters = source["drive_letters"];
	        this.partition_style = source["partition_style"];
	        this.allowed = source["allowed"];
	        this.block_reason = source["block_reason"];
	    }
	}
	export class ImageInspection {
	    path: string;
	    compression: string;
	    size_bytes: number;
	    has_mbr: boolean;
	    has_active_mbr: boolean;
	    has_gpt: boolean;
	    has_iso9660: boolean;
	    has_el_torito: boolean;
	    is_isohybrid: boolean;
	    is_portable_dual: boolean;
	    is_windows_iso: boolean;
	    has_large_wim: boolean;
	    recommended_mode: string;
	    boot_summary: string;
	    notes?: string;
	
	    static createFrom(source: any = {}) {
	        return new ImageInspection(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.compression = source["compression"];
	        this.size_bytes = source["size_bytes"];
	        this.has_mbr = source["has_mbr"];
	        this.has_active_mbr = source["has_active_mbr"];
	        this.has_gpt = source["has_gpt"];
	        this.has_iso9660 = source["has_iso9660"];
	        this.has_el_torito = source["has_el_torito"];
	        this.is_isohybrid = source["is_isohybrid"];
	        this.is_portable_dual = source["is_portable_dual"];
	        this.is_windows_iso = source["is_windows_iso"];
	        this.has_large_wim = source["has_large_wim"];
	        this.recommended_mode = source["recommended_mode"];
	        this.boot_summary = source["boot_summary"];
	        this.notes = source["notes"];
	    }
	}

}

