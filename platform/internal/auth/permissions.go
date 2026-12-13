package auth

// Permission is something an API route requires.
type Permission string

const (
	UserRead           Permission = "user:read"
	TokensRead         Permission = "tokens:read"
	TokensWrite        Permission = "tokens:write"
	AccountRead        Permission = "account:read"
	WorkersScriptsRead Permission = "workers.scripts:read"
	WorkersScriptsEdit Permission = "workers.scripts:write"
	D1Read             Permission = "d1:read"
	D1Edit             Permission = "d1:write"
	R2Read             Permission = "r2:read"
	R2Edit             Permission = "r2:write"
	KVRead             Permission = "kv:read"
	KVEdit             Permission = "kv:write"
	QueuesRead         Permission = "queues:read"
	QueuesEdit         Permission = "queues:write"
	HomeflareAdmin     Permission = "homeflare:admin"

	// Finer permissions, split from Workers Scripts and Homeflare Admin,
	// which still grant them.
	WorkersTailRead Permission = "workers.tail:read"   // logs, live tails, issues
	AnalyticsRead   Permission = "analytics:read"      // metrics, usage, overview
	BuildsRead      Permission = "workers.builds:read" // builds and git links
	BuildsEdit      Permission = "workers.builds:write"
	RoutesRead      Permission = "workers.routes:read" // routes, custom domains, zones
	RoutesEdit      Permission = "workers.routes:write"
	PoolsRead       Permission = "pools:read"
	PoolsEdit       Permission = "pools:write"
	AIRead          Permission = "ai:read" // the AI gateway's providers and models
	AIEdit          Permission = "ai:write"
	DNSRead         Permission = "dns:read" // Homeflare's DNS and zones
	DNSEdit         Permission = "dns:write"
	SystemRead      Permission = "system:read" // processes, services, routing rules, containers, object storage
	SystemEdit      Permission = "system:write"
)

// accountScoped reports whether perm is used on an account's resources, so
// a token's resources limit it; user and token permissions aren't.
func accountScoped(perm Permission) bool {
	return perm != UserRead && perm != TokensRead && perm != TokensWrite
}

// PermissionGroup mirrors Cloudflare's permission groups. Names follow
// Cloudflare's where an equivalent exists, so scripts can ask for familiar ones.
type PermissionGroup struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
	grants []Permission
}

const (
	scopeAccount = "com.cloudflare.api.account"
	scopeUser    = "com.cloudflare.api.user"
)

// PermissionGroups is the subset Homeflare supports. IDs are Homeflare's own and stable.
var PermissionGroups = []PermissionGroup{
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7001", Name: "User Details Read", Scopes: []string{scopeUser}, grants: []Permission{UserRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7002", Name: "API Tokens Read", Scopes: []string{scopeUser}, grants: []Permission{TokensRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7003", Name: "API Tokens Write", Scopes: []string{scopeUser}, grants: []Permission{TokensRead, TokensWrite}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7004", Name: "Account Settings Read", Scopes: []string{scopeAccount}, grants: []Permission{AccountRead}},
	// Workers Scripts keeps everything it granted before the finer groups.
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7005", Name: "Workers Scripts Read", Scopes: []string{scopeAccount}, grants: []Permission{
		WorkersScriptsRead, AccountRead, WorkersTailRead, AnalyticsRead, BuildsRead, RoutesRead, PoolsRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7006", Name: "Workers Scripts Write", Scopes: []string{scopeAccount}, grants: []Permission{
		WorkersScriptsRead, WorkersScriptsEdit, AccountRead, WorkersTailRead, AnalyticsRead, BuildsRead, BuildsEdit, RoutesRead, RoutesEdit, PoolsRead, PoolsEdit}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7010", Name: "Workers Tail Read", Scopes: []string{scopeAccount}, grants: []Permission{WorkersTailRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7011", Name: "Account Analytics Read", Scopes: []string{scopeAccount}, grants: []Permission{AnalyticsRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7012", Name: "Workers Builds Read", Scopes: []string{scopeAccount}, grants: []Permission{BuildsRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7013", Name: "Workers Builds Write", Scopes: []string{scopeAccount}, grants: []Permission{BuildsRead, BuildsEdit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7014", Name: "Workers Routes Read", Scopes: []string{scopeAccount}, grants: []Permission{RoutesRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7015", Name: "Workers Routes Write", Scopes: []string{scopeAccount}, grants: []Permission{RoutesRead, RoutesEdit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7008", Name: "D1 Read", Scopes: []string{scopeAccount}, grants: []Permission{D1Read, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7009", Name: "D1 Write", Scopes: []string{scopeAccount}, grants: []Permission{D1Read, D1Edit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f700a", Name: "Workers R2 Storage Read", Scopes: []string{scopeAccount}, grants: []Permission{R2Read, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f700b", Name: "Workers R2 Storage Write", Scopes: []string{scopeAccount}, grants: []Permission{R2Read, R2Edit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f700c", Name: "Workers KV Storage Read", Scopes: []string{scopeAccount}, grants: []Permission{KVRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f700d", Name: "Workers KV Storage Write", Scopes: []string{scopeAccount}, grants: []Permission{KVRead, KVEdit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f700e", Name: "Queues Read", Scopes: []string{scopeAccount}, grants: []Permission{QueuesRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f700f", Name: "Queues Write", Scopes: []string{scopeAccount}, grants: []Permission{QueuesRead, QueuesEdit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7016", Name: "Workers AI Read", Scopes: []string{scopeAccount}, grants: []Permission{AIRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7017", Name: "Workers AI Write", Scopes: []string{scopeAccount}, grants: []Permission{AIRead, AIEdit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7018", Name: "Homeflare Pools Read", Scopes: []string{scopeAccount}, grants: []Permission{PoolsRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7019", Name: "Homeflare Pools Write", Scopes: []string{scopeAccount}, grants: []Permission{PoolsRead, PoolsEdit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f701a", Name: "DNS Read", Scopes: []string{scopeAccount}, grants: []Permission{DNSRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f701b", Name: "DNS Write", Scopes: []string{scopeAccount}, grants: []Permission{DNSRead, DNSEdit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f701c", Name: "Homeflare System Read", Scopes: []string{scopeAccount}, grants: []Permission{SystemRead, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f701d", Name: "Homeflare System Write", Scopes: []string{scopeAccount}, grants: []Permission{SystemRead, SystemEdit, AccountRead}},
	{ID: "a1b6f3c0e1d24f7f9a2b3c4d5e6f7007", Name: "Homeflare Admin", Scopes: []string{scopeAccount, scopeUser}, grants: []Permission{
		UserRead, TokensRead, TokensWrite, AccountRead, WorkersScriptsRead, WorkersScriptsEdit,
		D1Read, D1Edit, R2Read, R2Edit, KVRead, KVEdit, QueuesRead, QueuesEdit, HomeflareAdmin,
		WorkersTailRead, AnalyticsRead, BuildsRead, BuildsEdit, RoutesRead, RoutesEdit, PoolsRead, PoolsEdit,
		AIRead, AIEdit, DNSRead, DNSEdit, SystemRead, SystemEdit,
	}},
}

// AdminGroupID is the group given to the first token created at setup.
const AdminGroupID = "a1b6f3c0e1d24f7f9a2b3c4d5e6f7007"

// FindGroup looks a group up by ID or, failing that, by name.
func FindGroup(idOrName string) (PermissionGroup, bool) {
	for _, g := range PermissionGroups {
		if g.ID == idOrName || g.Name == idOrName {
			return g, true
		}
	}
	return PermissionGroup{}, false
}

func grants(groupID string, perm Permission) bool {
	g, ok := FindGroup(groupID)
	if !ok {
		return false
	}
	for _, p := range g.grants {
		if p == perm {
			return true
		}
	}
	return false
}

// Permissions lists what the group grants.
func (g PermissionGroup) Permissions() []Permission {
	return append([]Permission(nil), g.grants...)
}
