package config

// WorkersConfig configures the build, serving and credential infrastructure.
type WorkersConfig struct {
	RuntimeConfig        WorkerRuntimeConfig      `json:"runtime_config"`
	WorkerLogReceiver    *WorkerLogReceiverConfig `json:"worker_log_receiver,omitempty"`
	WorkerLogOTLPAddress string                   `json:"worker_log_otlp_address,omitempty"`
	WorkerLogQueryURL    string                   `json:"worker_log_query_url,omitempty"`
	// ManageNetworkPolicies enables local-first NetworkPolicy generation and application.
	ManageNetworkPolicies bool `json:"manage_network_policies,omitempty"`
	// LocalDatabaseEgress configures PostgreSQL destinations in the local-first
	// serving pods' Kubernetes NetworkPolicy.
	LocalDatabaseEgress []WorkerDatabaseEgress `json:"local_database_egress,omitempty"`
	// DatabaseOriginCAFile adds public CA certificates to the workerd
	// network service used by versions with PostgreSQL bindings.
	DatabaseOriginCAFile string `json:"database_origin_ca_file,omitempty"`
	// RuntimeAPIURL overrides the cluster Service used by workerd to call the
	// authenticated Runtime API. Only deployment operators may configure it.
	RuntimeAPIURL                string                     `json:"runtime_api_url,omitempty"`
	ObjectStorage                *WorkerObjectStorageConfig `json:"object_storage,omitempty"`
	GatewayRequestTimeoutSeconds int                        `json:"gateway_request_timeout_seconds"`
	ReconcileConcurrency         int                        `json:"reconcile_concurrency"`
	RepositoryProviders          []WorkerRepositoryProvider `json:"repository_providers"`
	Namespace                    string                     `json:"namespace"`
	BuilderImage                 string                     `json:"builder_image"`
	BuilderPullPolicy            string                     `json:"builder_pull_policy"`
	BuilderBuildResources        BuilderResources           `json:"builder_build_resources,omitempty"`
	BuilderPackResources         BuilderResources           `json:"builder_pack_resources,omitempty"`
	BuilderNodeSelector          map[string]string          `json:"builder_node_selector,omitempty"`
	BuilderTolerations           []BuilderToleration        `json:"builder_tolerations,omitempty"`
	BuilderInputMode             string                     `json:"builder_input_mode,omitempty"`
	BuilderLogs                  *BuilderLogsConfig         `json:"builder_logs,omitempty"`
	// BuilderRuntimeClass selects an optional Kubernetes RuntimeClass for
	// untrusted project builds (for example gVisor or Kata Containers).
	BuilderRuntimeClass string `json:"builder_runtime_class"`
	// BuilderTimeoutSeconds bounds both Kubernetes Jobs and trusted local-dev
	// builds. Project dependency installation needs a larger budget than the
	// direct single-file compiler.
	BuilderTimeoutSeconds int `json:"builder_timeout_seconds"`
	// BuilderMode selects the build executor: "kubernetes" creates a Job;
	// "local" runs workers/builder/build-worker.mjs on the control-plane host.
	BuilderMode   string `json:"builder_mode"`
	BuilderScript string `json:"builder_script"`
	// NPMRegistry is the single trusted public/package-proxy origin accepted by
	// package-lock files. Credentials are intentionally not supported here.
	NPMRegistry string `json:"npm_registry"`
	// RuntimePools is infrastructure-only. Organization APIs expose only the
	// deployment-defined network profiles; access modes, pool ids and services
	// never leave the system scope.
	RuntimePools []WorkerRuntimePool `json:"runtime_pools"`
	// ProtectedEgressCIDRs blocks deployment-owned addresses even when publicly routed.
	ProtectedEgressCIDRs []string `json:"protected_egress_cidrs,omitempty"`
	// ValidatorPool optionally selects one pool's dedicated validator for all
	// candidates. Empty selects a Ready serving Pod in the business pool.
	ValidatorPool string `json:"validator_pool,omitempty"`
	// NetworkProfiles are the deployment-defined product choices shown to
	// organization users. Profiles describe intent; pool ids, Gateway names and
	// enforcement details remain infrastructure-only.
	NetworkProfiles []WorkerNetworkProfile `json:"network_profiles"`
	// Kubernetes connection settings are regular application configuration.
	// They intentionally live here instead of being read from hidden process
	// environment variables so every runtime input passes through LoadConfig.
	KubernetesAPI       string `json:"kubernetes_api"`
	KubernetesTokenFile string `json:"kubernetes_token_file"`
	KubernetesCAFile    string `json:"kubernetes_ca_file"`
	// An explicit kubeconfig is an alternative to the API/token/CA settings.
	// Empty context selects current-context from that file, never from the host.
	KubernetesKubeconfigFile string `json:"kubernetes_kubeconfig_file,omitempty"`
	KubernetesContext        string `json:"kubernetes_context,omitempty"`
	// Gateways and Domains are the routing catalog. Neither carries a network
	// classification: a domain is just a suffix plus which Gateway instance
	// serves it. Label is display text and never participates in routing.
	Gateways       []WorkerGateway `json:"gateways"`
	Domains        []WorkerDomain  `json:"domains"`
	ManagedOrigins []ManagedOrigin `json:"managed_origins,omitempty"`
	// CustomDomainPreviewMode does not affect the platform's default preview URLs.
	CustomDomainPreviewMode string `json:"custom_domain_preview_mode,omitempty"`
	// SecretsKeys is a versioned ring of base64-encoded 32-byte AES keys used
	// only by the control plane. Keep old versions while retained Versions
	// reference them; new writes use SecretsActiveKey.
	SecretsKeys                  map[string]string           `json:"secrets_keys"`
	SecretsActiveKey             string                      `json:"secrets_active_key"`
	ArtifactStorage              WorkerArtifactStorageConfig `json:"artifact_storage"`
	SiteBarAutoHideSeconds       int                         `json:"site_bar_auto_hide_seconds,omitempty"`
	SiteBarGuideURL              string                      `json:"site_bar_guide_url,omitempty"`
	GradualAssetRetentionSeconds int                         `json:"gradual_asset_retention_seconds,omitempty"`
	PreviewLimit                 int                         `json:"preview_limit"`
	// Limits configures static-asset and local-upload size caps; omitted fields
	// fall back to Cloudflare-aligned defaults.
	Limits WorkerLimitsConfig `json:"limits,omitempty"`
	// CloneDirectory is where repository checkouts are written during a build.
	// Required when the control plane runs with a read-only root filesystem.
	CloneDirectory string `json:"clone_directory"`
}

type WorkerRuntimePool struct {
	ID             string                 `json:"id"`
	Access         []string               `json:"access"`
	Labels         map[string]string      `json:"labels"`
	PrivateEgress  string                 `json:"private_egress"`
	PublicEgress   string                 `json:"public_egress"`
	RuntimeService string                 `json:"runtime_service"`
	Execution      WorkerExecutionPool    `json:"execution"`
	Deployment     *RuntimePoolDeployment `json:"deployment,omitempty"`
	// ValidatorService selects a dedicated workerd Deployment that loads version
	// candidates before commit when selected by ValidatorPool. It must not be
	// the serving RuntimeService; other pools may omit it.
	ValidatorService        string `json:"validator_service"`
	ValidatorManagementBase string `json:"validator_management_base"`
	RuntimeToken            string `json:"runtime_token"`
	ValidatorToken          string `json:"validator_token"`
	ManagementToken         string `json:"management_token"`
	Default                 bool   `json:"default"`
}

type WorkerExecutionPool struct {
	Streams              *WorkerStreamAdmission `json:"streams,omitempty"`
	ComputeProcesses     *int                   `json:"compute_processes,omitempty"`
	ComputeHosts         []string               `json:"compute_hosts,omitempty"`
	OrdinaryInFlight     int                    `json:"ordinary_in_flight,omitempty"`
	ComputeInFlight      int                    `json:"compute_in_flight,omitempty"`
	PeerOrdinaryInFlight int                    `json:"peer_ordinary_in_flight,omitempty"`
	PeerComputeInFlight  int                    `json:"peer_compute_in_flight,omitempty"`
	CPUHighMilli         int                    `json:"cpu_high_millicores,omitempty"`
	CPUReserveMilli      int                    `json:"cpu_reserve_millicores,omitempty"`
	MemoryReserveMiB     int                    `json:"memory_reserve_mib,omitempty"`
	MaxLoadedPerProcess  int                    `json:"max_loaded_per_process,omitempty"`
	MaxColdInFlight      int                    `json:"max_cold_in_flight,omitempty"`
	PeerCooldownMS       int                    `json:"peer_cooldown_ms,omitempty"`
}

type WorkerStreamAdmission struct {
	SSEPaths        []string `json:"sse_paths,omitempty"`
	PerProcess      int      `json:"per_process,omitempty"`
	PerExecutionPod int      `json:"per_execution_pod,omitempty"`
	PerIngressPod   int      `json:"per_ingress_pod,omitempty"`
	PerPeer         int      `json:"per_peer,omitempty"`
}

type WorkerNetworkRequirements struct {
	Ingress       []string `json:"ingress"`
	PrivateEgress string   `json:"private_egress"`
	PublicEgress  string   `json:"public_egress"`
}

// WorkerNetworkProfile is a configurable product-facing bundle. It deliberately
// contains selectors and requirements instead of a pool id, so changing the
// infrastructure layout does not leak into organization APIs or saved intent.
type WorkerNetworkProfile struct {
	ID             string                    `json:"id"`
	Name           string                    `json:"name"`
	Description    string                    `json:"description"`
	DomainSelector map[string]string         `json:"domain_selector"`
	PoolSelector   map[string]string         `json:"pool_selector"`
	Requirements   WorkerNetworkRequirements `json:"requirements"`
	Approval       string                    `json:"approval"`
	Visibility     string                    `json:"visibility"`
	Default        bool                      `json:"default"`
}

// WorkerGateway is one Gateway instance the control plane writes routes to.
// Separate instances are the isolation boundary: a request entering instance A
// can only match hostnames present in A's route table.
type WorkerGateway struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Section   string `json:"section"`
	// Scheme declares the external URL scheme terminated at this Gateway
	// ("https" by default, or "http" for plain-HTTP dev/internal gateways).
	Scheme string `json:"scheme,omitempty"`
}

type WorkerDomainType string

const (
	WorkerDomainDefault     WorkerDomainType = "worker_default"
	WorkerDomainCustom      WorkerDomainType = "worker_custom"
	WorkerDomainApplication WorkerDomainType = "application"
)

// WorkerDomain is one platform suffix with explicitly enabled uses.
// Access, Labels and Gateway are infrastructure metadata used to resolve a
// Network Profile. Only the filtered domain id/name/display label is returned
// to organization users.
type WorkerDomain struct {
	Types   []WorkerDomainType `json:"types"`
	ID      string             `json:"id"`
	Domain  string             `json:"domain"`
	Label   string             `json:"label"`
	Gateway string             `json:"gateway"`
	// Access is a stable infrastructure primitive used by profile requirements.
	// It is deliberately not returned to organization APIs.
	Access string `json:"access"`
	// Labels are deployment metadata used by Network Profile selectors. They
	// are not returned to organization APIs.
	Labels map[string]string `json:"labels"`
	// Default selects this domain for newly created environments.
	Default bool `json:"default"`
	// StaticDomain overrides the static-asset host served through this domain's
	// Gateway. Empty derives "static." + Domain.
	StaticDomain  string   `json:"static_domain"`
	ReservedHosts []string `json:"reserved_hosts,omitempty"`
}

type WorkerDatabaseEgress struct {
	CIDR string `json:"cidr"`
	Port int    `json:"port"`
}
