export namespace storage {
	
	export class AuthCookies {
	    accessToken: string;
	    accessTokenId: string;
	    transactionId: string;
	    visitorId: string;
	    refreshToken: string;
	    idToken: string;
	    expiresIn: number;
	    expiresAt: string;
	
	    static createFrom(source: any = {}) {
	        return new AuthCookies(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.accessToken = source["accessToken"];
	        this.accessTokenId = source["accessTokenId"];
	        this.transactionId = source["transactionId"];
	        this.visitorId = source["visitorId"];
	        this.refreshToken = source["refreshToken"];
	        this.idToken = source["idToken"];
	        this.expiresIn = source["expiresIn"];
	        this.expiresAt = source["expiresAt"];
	    }
	}
	export class Account {
	    id: string;
	    email: string;
	    password: string;
	    login_proxy: string;
	    status: string;
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	    auth_cookies: AuthCookies;
	    device_fingerprint?: Record<string, any>;
	    all_cookies?: any[];
	    shape_headers: Record<string, string>;
	    shape_headers_source: string;
	    // Go type: time
	    shape_expires_at: any;
	    // Go type: time
	    last_login_at: any;
	
	    static createFrom(source: any = {}) {
	        return new Account(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.email = source["email"];
	        this.password = source["password"];
	        this.login_proxy = source["login_proxy"];
	        this.status = source["status"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
	        this.auth_cookies = this.convertValues(source["auth_cookies"], AuthCookies);
	        this.device_fingerprint = source["device_fingerprint"];
	        this.all_cookies = source["all_cookies"];
	        this.shape_headers = source["shape_headers"];
	        this.shape_headers_source = source["shape_headers_source"];
	        this.shape_expires_at = this.convertValues(source["shape_expires_at"], null);
	        this.last_login_at = this.convertValues(source["last_login_at"], null);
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
	export class AccountGroup {
	    id: string;
	    name: string;
	    account_ids: string[];
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	
	    static createFrom(source: any = {}) {
	        return new AccountGroup(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.account_ids = source["account_ids"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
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
	
	export class BillingAddress {
	    firstName: string;
	    lastName: string;
	    addressLine1: string;
	    addressLine2: string;
	    city: string;
	    state: string;
	    zipCode: string;
	    phone: string;
	    country: string;
	
	    static createFrom(source: any = {}) {
	        return new BillingAddress(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.firstName = source["firstName"];
	        this.lastName = source["lastName"];
	        this.addressLine1 = source["addressLine1"];
	        this.addressLine2 = source["addressLine2"];
	        this.city = source["city"];
	        this.state = source["state"];
	        this.zipCode = source["zipCode"];
	        this.phone = source["phone"];
	        this.country = source["country"];
	    }
	}
	export class BotSettings {
	    checkout_quantity: number;
	    max_checkout_attempts: number;
	    harvester_count: number;
	    harvest_interval: number;
	    target_monitor: number;
	    max_retries: number;
	    cookie_wait_timeout: number;
	    retry_delay_seconds: number;
	    min_cookie_quality: number;
	    max_cookies: number;
	    cookie_ttl_seconds: number;
	    active_harvester: string;
	    harvester_engine: string;
	    gorod_proxy_group_id: string;
	    chromedp_proxy_group_id: string;
	    playwright_proxy_group_id: string;
	    cdp_proxy_group_id: string;
	    gatsbie_api_proxy_group_id: string;
	    proxy_input: string;
	    use_localhost: boolean;
	    use_api: boolean;
	    gatsbie_api_key: string;
	    use_experimental_fingerprints: boolean;
	    server_url: string;
	    railway_url: string;
	    license_key: string;
	    last_license_status_code?: number;
	    enable_server_alerts: boolean;
	    bot_version: string;
	
	    static createFrom(source: any = {}) {
	        return new BotSettings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.checkout_quantity = source["checkout_quantity"];
	        this.max_checkout_attempts = source["max_checkout_attempts"];
	        this.harvester_count = source["harvester_count"];
	        this.harvest_interval = source["harvest_interval"];
	        this.target_monitor = source["target_monitor"];
	        this.max_retries = source["max_retries"];
	        this.cookie_wait_timeout = source["cookie_wait_timeout"];
	        this.retry_delay_seconds = source["retry_delay_seconds"];
	        this.min_cookie_quality = source["min_cookie_quality"];
	        this.max_cookies = source["max_cookies"];
	        this.cookie_ttl_seconds = source["cookie_ttl_seconds"];
	        this.active_harvester = source["active_harvester"];
	        this.harvester_engine = source["harvester_engine"];
	        this.gorod_proxy_group_id = source["gorod_proxy_group_id"];
	        this.chromedp_proxy_group_id = source["chromedp_proxy_group_id"];
	        this.playwright_proxy_group_id = source["playwright_proxy_group_id"];
	        this.cdp_proxy_group_id = source["cdp_proxy_group_id"];
	        this.gatsbie_api_proxy_group_id = source["gatsbie_api_proxy_group_id"];
	        this.proxy_input = source["proxy_input"];
	        this.use_localhost = source["use_localhost"];
	        this.use_api = source["use_api"];
	        this.gatsbie_api_key = source["gatsbie_api_key"];
	        this.use_experimental_fingerprints = source["use_experimental_fingerprints"];
	        this.server_url = source["server_url"];
	        this.railway_url = source["railway_url"];
	        this.license_key = source["license_key"];
	        this.last_license_status_code = source["last_license_status_code"];
	        this.enable_server_alerts = source["enable_server_alerts"];
	        this.bot_version = source["bot_version"];
	    }
	}
	export class BrowserEntry {
	    name: string;
	    path: string;
	
	    static createFrom(source: any = {}) {
	        return new BrowserEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.path = source["path"];
	    }
	}
	export class CardInfo {
	    cardNumber: string;
	    cardName: string;
	    expiryMonth: string;
	    expiryYear: string;
	    cvv: string;
	    cardType: string;
	
	    static createFrom(source: any = {}) {
	        return new CardInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.cardNumber = source["cardNumber"];
	        this.cardName = source["cardName"];
	        this.expiryMonth = source["expiryMonth"];
	        this.expiryYear = source["expiryYear"];
	        this.cvv = source["cvv"];
	        this.cardType = source["cardType"];
	    }
	}
	export class HarvesterConfig {
	    id: string;
	    name: string;
	    type: string;
	    proxyGroupId: string;
	    browsers: BrowserEntry[];
	    windowCount: number;
	    // Go type: time
	    createdAt: any;
	    // Go type: time
	    updatedAt: any;
	
	    static createFrom(source: any = {}) {
	        return new HarvesterConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.type = source["type"];
	        this.proxyGroupId = source["proxyGroupId"];
	        this.browsers = this.convertValues(source["browsers"], BrowserEntry);
	        this.windowCount = source["windowCount"];
	        this.createdAt = this.convertValues(source["createdAt"], null);
	        this.updatedAt = this.convertValues(source["updatedAt"], null);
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
	export class MonitorConfig {
	    mode: string;
	    skus: string[];
	    proxy_group_id: string;
	    monitor_delay: number;
	    target_rps?: number;
	    initial_workers?: number;
	    max_workers?: number;
	    min_workers?: number;
	
	    static createFrom(source: any = {}) {
	        return new MonitorConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.mode = source["mode"];
	        this.skus = source["skus"];
	        this.proxy_group_id = source["proxy_group_id"];
	        this.monitor_delay = source["monitor_delay"];
	        this.target_rps = source["target_rps"];
	        this.initial_workers = source["initial_workers"];
	        this.max_workers = source["max_workers"];
	        this.min_workers = source["min_workers"];
	    }
	}
	export class ShippingAddress {
	    first_name: string;
	    last_name: string;
	    address_line1: string;
	    address_line2: string;
	    city: string;
	    state: string;
	    zip_code: string;
	    phone_number: string;
	    country: string;
	
	    static createFrom(source: any = {}) {
	        return new ShippingAddress(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.first_name = source["first_name"];
	        this.last_name = source["last_name"];
	        this.address_line1 = source["address_line1"];
	        this.address_line2 = source["address_line2"];
	        this.city = source["city"];
	        this.state = source["state"];
	        this.zip_code = source["zip_code"];
	        this.phone_number = source["phone_number"];
	        this.country = source["country"];
	    }
	}
	export class Profile {
	    id: string;
	    name: string;
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	    shipping_address: ShippingAddress;
	    billing_address: BillingAddress;
	    card_info: CardInfo;
	    address_ids: Record<string, string>;
	    payment_ids: Record<string, string>;
	
	    static createFrom(source: any = {}) {
	        return new Profile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
	        this.shipping_address = this.convertValues(source["shipping_address"], ShippingAddress);
	        this.billing_address = this.convertValues(source["billing_address"], BillingAddress);
	        this.card_info = this.convertValues(source["card_info"], CardInfo);
	        this.address_ids = source["address_ids"];
	        this.payment_ids = source["payment_ids"];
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
	export class ProfileGroup {
	    id: string;
	    name: string;
	    profile_ids: string[];
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	
	    static createFrom(source: any = {}) {
	        return new ProfileGroup(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.profile_ids = source["profile_ids"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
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
	export class Proxy {
	    host: string;
	    port: number;
	    username: string;
	    password: string;
	
	    static createFrom(source: any = {}) {
	        return new Proxy(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.host = source["host"];
	        this.port = source["port"];
	        this.username = source["username"];
	        this.password = source["password"];
	    }
	}
	export class ProxyGroup {
	    id: string;
	    name: string;
	    proxies: Proxy[];
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	
	    static createFrom(source: any = {}) {
	        return new ProxyGroup(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.proxies = this.convertValues(source["proxies"], Proxy);
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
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
	
	export class Task {
	    id: string;
	    status: string;
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	    // Go type: time
	    last_used: any;
	    task_type: string;
	    monitor_config?: MonitorConfig;
	    account_id: string;
	    profile_id: string;
	    proxy: string;
	    user_agent: string;
	    assigned_proxy: string;
	    checkout_attempts: Record<string, number>;
	    checkout_attempt_times: Record<string, time.Time>;
	    multi_cart_attempts: Record<string, number>;
	    multi_cart_attempt_times: Record<string, time.Time>;
	    allowed_skus?: string[];
	    quantity?: number;
	    force_ping?: boolean;
	    fast_mode?: boolean;
	    max_checkout_attempts?: number;
	    stop_after_success?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Task(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.status = source["status"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
	        this.last_used = this.convertValues(source["last_used"], null);
	        this.task_type = source["task_type"];
	        this.monitor_config = this.convertValues(source["monitor_config"], MonitorConfig);
	        this.account_id = source["account_id"];
	        this.profile_id = source["profile_id"];
	        this.proxy = source["proxy"];
	        this.user_agent = source["user_agent"];
	        this.assigned_proxy = source["assigned_proxy"];
	        this.checkout_attempts = source["checkout_attempts"];
	        this.checkout_attempt_times = this.convertValues(source["checkout_attempt_times"], time.Time, true);
	        this.multi_cart_attempts = source["multi_cart_attempts"];
	        this.multi_cart_attempt_times = this.convertValues(source["multi_cart_attempt_times"], time.Time, true);
	        this.allowed_skus = source["allowed_skus"];
	        this.quantity = source["quantity"];
	        this.force_ping = source["force_ping"];
	        this.fast_mode = source["fast_mode"];
	        this.max_checkout_attempts = source["max_checkout_attempts"];
	        this.stop_after_success = source["stop_after_success"];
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
	export class TaskGroup {
	    id: string;
	    name: string;
	    task_ids: string[];
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	
	    static createFrom(source: any = {}) {
	        return new TaskGroup(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.task_ids = source["task_ids"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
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
	export class WebhookConfig {
	    url: string;
	    enabled: boolean;
	
	    static createFrom(source: any = {}) {
	        return new WebhookConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.url = source["url"];
	        this.enabled = source["enabled"];
	    }
	}

}

