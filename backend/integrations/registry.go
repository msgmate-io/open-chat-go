package integrations

import (
	extgen "backend/integrations/externalintegrations"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"

	extiface "github.com/msgmate-io/go-integration-interface/integrationinterface"
)

var (
	registryMu sync.RWMutex
	loaded     bool
	registry   = map[string]extiface.Definition{}
)

func normalizeIntegrationName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// legacyIntegrationNameAliases maps deprecated integration names to their
// canonical identity for compatibility with existing config/bot state. Keep the
// alias server-side only: aliases are never registered as separate
// integrations (that would duplicate settings/access rows).
var legacyIntegrationNameAliases = map[string]string{
	"docker_sandbox": "msgmate_sandboxes",
}

// ResolveIntegrationNameAlias resolves a deprecated integration name to its
// canonical name and reports whether it was a legacy alias.
func ResolveIntegrationNameAlias(name string) (string, bool) {
	normalized := normalizeIntegrationName(name)
	if canonical, ok := legacyIntegrationNameAliases[normalized]; ok {
		return canonical, true
	}
	return normalized, false
}

func normalizeFrontendRoute(route string) string {
	route = strings.TrimSpace(route)
	if route == "" {
		return ""
	}
	if !strings.HasPrefix(route, "/") {
		route = "/" + route
	}
	if route != "/" && strings.HasSuffix(route, "/") {
		route = strings.TrimSuffix(route, "/")
	}
	return route
}

func expectedIntegrationFrontendPrefix(name string) string {
	return "/integrations/" + normalizeIntegrationName(name)
}

func normalizeFrontendAssetPath(assetPath string) string {
	assetPath = strings.TrimSpace(assetPath)
	if assetPath == "" {
		return ""
	}
	assetPath = strings.TrimPrefix(assetPath, "/")
	assetPath = path.Clean(assetPath)
	if assetPath == "." {
		return ""
	}
	if strings.HasPrefix(assetPath, "../") || assetPath == ".." {
		return ""
	}
	return assetPath
}

func normalizeRuntimeEnvKey(key string) string {
	return strings.ToUpper(strings.TrimSpace(key))
}

func validRuntimeEnvFieldType(fieldType string) bool {
	switch fieldType {
	case "string", "bool", "number", "select", "json", "secret":
		return true
	default:
		return false
	}
}

func normalizeRuntimeConfigAliasKey(key string) string {
	return strings.ToLower(strings.TrimSpace(key))
}

func validateAndNormalizeDefinition(def extiface.Definition) (extiface.Definition, error) {
	name := normalizeIntegrationName(def.Name)
	if name == "" {
		return def, fmt.Errorf("integration name is required")
	}
	def.Name = name

	frontendRoutes := make([]extiface.FrontendRoute, 0, len(def.FrontendRoutes))
	for idx, route := range def.FrontendRoutes {
		routePath := normalizeFrontendRoute(route.Route)
		if routePath == "" {
			return def, fmt.Errorf("integration %q frontend_routes[%d] is missing route", name, idx)
		}
		if strings.Contains(routePath, " ") {
			return def, fmt.Errorf("integration %q frontend route %q must not include method prefixes", name, routePath)
		}
		if strings.HasPrefix(routePath, "/api/") || routePath == "/api" {
			return def, fmt.Errorf("integration %q frontend route %q cannot use /api prefix", name, routePath)
		}
		expectedPrefix := expectedIntegrationFrontendPrefix(name)
		if !route.Root && routePath != expectedPrefix && !strings.HasPrefix(routePath, expectedPrefix+"/") {
			return def, fmt.Errorf("integration %q frontend route %q must be under %q (or set Root)", name, routePath, expectedPrefix)
		}
		if route.Handler == nil {
			return def, fmt.Errorf("integration %q frontend route %q is missing handler", name, routePath)
		}
		route.Route = routePath
		frontendRoutes = append(frontendRoutes, route)
	}
	def.FrontendRoutes = frontendRoutes

	frontendPages := make([]extiface.FrontendPage, 0, len(def.FrontendPages))
	if len(def.FrontendPages) > 0 && def.FrontendAssets == nil {
		return def, fmt.Errorf("integration %q defines frontend pages but no frontend assets filesystem", name)
	}
	for idx, page := range def.FrontendPages {
		routePath := normalizeFrontendRoute(page.Route)
		if routePath == "" {
			return def, fmt.Errorf("integration %q frontend_pages[%d] is missing route", name, idx)
		}
		if strings.Contains(routePath, " ") {
			return def, fmt.Errorf("integration %q frontend page route %q must not include method prefixes", name, routePath)
		}
		if strings.HasPrefix(routePath, "/api/") || routePath == "/api" {
			return def, fmt.Errorf("integration %q frontend page route %q cannot use /api prefix", name, routePath)
		}
		expectedPrefix := expectedIntegrationFrontendPrefix(name)
		if !page.Root && routePath != expectedPrefix && !strings.HasPrefix(routePath, expectedPrefix+"/") {
			return def, fmt.Errorf("integration %q frontend page route %q must be under %q (or set Root)", name, routePath, expectedPrefix)
		}
		assetPath := normalizeFrontendAssetPath(page.AssetPath)
		if assetPath == "" {
			return def, fmt.Errorf("integration %q frontend page route %q has invalid asset path %q", name, routePath, page.AssetPath)
		}
		page.Route = routePath
		page.AssetPath = assetPath
		frontendPages = append(frontendPages, page)
	}
	def.FrontendPages = frontendPages

	frontendDocs := make([]extiface.FrontendDoc, 0, len(def.FrontendDocs))
	if len(def.FrontendDocs) > 0 && def.FrontendAssets == nil {
		return def, fmt.Errorf("integration %q defines frontend docs but no frontend assets filesystem", name)
	}
	for idx, doc := range def.FrontendDocs {
		routePath := normalizeFrontendRoute(doc.Route)
		if routePath == "" {
			return def, fmt.Errorf("integration %q frontend_docs[%d] is missing route", name, idx)
		}
		if strings.Contains(routePath, " ") {
			return def, fmt.Errorf("integration %q frontend doc route %q must not include method prefixes", name, routePath)
		}
		if strings.HasPrefix(routePath, "/api/") || routePath == "/api" {
			return def, fmt.Errorf("integration %q frontend doc route %q cannot use /api prefix", name, routePath)
		}
		expectedPrefix := expectedIntegrationFrontendPrefix(name)
		if !doc.Root && routePath != expectedPrefix && !strings.HasPrefix(routePath, expectedPrefix+"/") {
			return def, fmt.Errorf("integration %q frontend doc route %q must be under %q (or set Root)", name, routePath, expectedPrefix)
		}
		assetPath := normalizeFrontendAssetPath(doc.AssetPath)
		if assetPath == "" {
			return def, fmt.Errorf("integration %q frontend doc route %q has invalid asset path %q", name, routePath, doc.AssetPath)
		}
		doc.Route = routePath
		doc.AssetPath = assetPath
		doc.Title = strings.TrimSpace(doc.Title)
		doc.Description = strings.TrimSpace(doc.Description)
		doc.Section = strings.TrimSpace(doc.Section)
		frontendDocs = append(frontendDocs, doc)
	}
	def.FrontendDocs = frontendDocs

	labels := make([]string, 0, len(def.Labels))
	seenLabels := map[string]struct{}{}
	for _, label := range def.Labels {
		trimmed := strings.TrimSpace(label)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, exists := seenLabels[key]; exists {
			continue
		}
		seenLabels[key] = struct{}{}
		labels = append(labels, trimmed)
	}
	def.Labels = labels

	runtimeEnvVars := make([]extiface.RuntimeEnvVar, 0, len(def.RuntimeEnvVars))
	runtimeEnvByKey := map[string]struct{}{}
	for idx, envVar := range def.RuntimeEnvVars {
		key := normalizeRuntimeEnvKey(envVar.Key)
		if key == "" {
			return def, fmt.Errorf("integration %q runtime_env_vars[%d] is missing key", name, idx)
		}
		if !strings.HasPrefix(key, "OCI_") {
			return def, fmt.Errorf("integration %q runtime env key %q must use OCI_ prefix", name, key)
		}
		if _, exists := runtimeEnvByKey[key]; exists {
			return def, fmt.Errorf("integration %q has duplicate runtime env key %q", name, key)
		}
		envVar.Key = key
		envVar.Label = strings.TrimSpace(envVar.Label)
		envVar.Group = strings.TrimSpace(envVar.Group)
		envVar.Default = strings.TrimSpace(envVar.Default)
		envVar.Placeholder = strings.TrimSpace(envVar.Placeholder)
		envVar.Description = strings.TrimSpace(envVar.Description)
		envVar.Type = strings.ToLower(strings.TrimSpace(envVar.Type))
		if envVar.Type != "" && !validRuntimeEnvFieldType(envVar.Type) {
			return def, fmt.Errorf("integration %q runtime env key %q has invalid type %q", name, key, envVar.Type)
		}
		options := make([]string, 0, len(envVar.Options))
		for _, option := range envVar.Options {
			trimmed := strings.TrimSpace(option)
			if trimmed != "" {
				options = append(options, trimmed)
			}
		}
		envVar.Options = options
		if envVar.Min != nil && envVar.Max != nil && *envVar.Min > *envVar.Max {
			return def, fmt.Errorf("integration %q runtime env key %q has min greater than max", name, key)
		}
		runtimeEnvVars = append(runtimeEnvVars, envVar)
		runtimeEnvByKey[key] = struct{}{}
	}
	def.RuntimeEnvVars = runtimeEnvVars

	runtimeConfigAliases := make([]extiface.RuntimeConfigAlias, 0, len(def.RuntimeConfigAliases))
	aliasByJSONKey := map[string]struct{}{}
	for idx, alias := range def.RuntimeConfigAliases {
		jsonKey := normalizeRuntimeConfigAliasKey(alias.JSONKey)
		if jsonKey == "" {
			return def, fmt.Errorf("integration %q runtime_config_aliases[%d] is missing json_key", name, idx)
		}
		envKey := normalizeRuntimeEnvKey(alias.EnvKey)
		if envKey == "" {
			return def, fmt.Errorf("integration %q runtime_config_aliases[%d] is missing env_key", name, idx)
		}
		if !strings.HasPrefix(envKey, "OCI_") {
			return def, fmt.Errorf("integration %q runtime config alias env_key %q must use OCI_ prefix", name, envKey)
		}
		if _, exists := runtimeEnvByKey[envKey]; !exists {
			return def, fmt.Errorf("integration %q runtime config alias %q references undeclared runtime env key %q", name, jsonKey, envKey)
		}
		if _, exists := aliasByJSONKey[jsonKey]; exists {
			return def, fmt.Errorf("integration %q has duplicate runtime config alias json_key %q", name, jsonKey)
		}
		alias.JSONKey = jsonKey
		alias.EnvKey = envKey
		runtimeConfigAliases = append(runtimeConfigAliases, alias)
		aliasByJSONKey[jsonKey] = struct{}{}
	}
	def.RuntimeConfigAliases = runtimeConfigAliases

	return def, nil
}

func EnsureLoaded() {
	registryMu.Lock()
	defer registryMu.Unlock()
	if loaded {
		return
	}
	registry = map[string]extiface.Definition{}
	runtimeEnvOwners := map[string]string{}
	for _, def := range extiface.List() {
		normalizedDef, err := validateAndNormalizeDefinition(def)
		if err != nil {
			log.Fatalf("invalid integration definition %q: %v", def.Name, err)
		}
		name := normalizedDef.Name
		if name == "" {
			continue
		}
		for _, envVar := range normalizedDef.RuntimeEnvVars {
			if owner, exists := runtimeEnvOwners[envVar.Key]; exists {
				log.Fatalf("duplicate integration runtime env key %q from %q and %q", envVar.Key, owner, name)
			}
			runtimeEnvOwners[envVar.Key] = name
		}
		registry[name] = normalizedDef
	}
	loaded = true
}

type RuntimeEnvVarDeclaration struct {
	IntegrationName string
	Key             string
	Sensitive       bool
	Description     string
}

type RuntimeConfigAliasDeclaration struct {
	IntegrationName string
	JSONKey         string
	EnvKey          string
	Description     string
}

type BotBootstrapDeclaration struct {
	IntegrationName string
	Index           int
	Config          extiface.BotBootstrapConfig
}

// BootstrapDeclaration exposes an integration's optional startup bootstrap hook.
type BootstrapDeclaration struct {
	IntegrationName string
	Bootstrap       extiface.BootstrapFunc
}

// BootstrapDeclarations returns the startup bootstrap hooks declared by loaded
// integrations, sorted by integration name.
func BootstrapDeclarations() []BootstrapDeclaration {
	EnsureLoaded()
	out := []BootstrapDeclaration{}
	for _, def := range List() {
		if def.Bootstrap == nil {
			continue
		}
		out = append(out, BootstrapDeclaration{
			IntegrationName: def.Name,
			Bootstrap:       def.Bootstrap,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].IntegrationName < out[j].IntegrationName
	})
	return out
}

func RuntimeEnvDeclarations() []RuntimeEnvVarDeclaration {
	EnsureLoaded()
	out := []RuntimeEnvVarDeclaration{}
	for _, def := range List() {
		for _, envVar := range def.RuntimeEnvVars {
			out = append(out, RuntimeEnvVarDeclaration{
				IntegrationName: def.Name,
				Key:             envVar.Key,
				Sensitive:       envVar.Sensitive,
				Description:     envVar.Description,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IntegrationName == out[j].IntegrationName {
			return out[i].Key < out[j].Key
		}
		return out[i].IntegrationName < out[j].IntegrationName
	})
	return out
}

func RuntimeConfigAliasDeclarations() []RuntimeConfigAliasDeclaration {
	EnsureLoaded()
	out := []RuntimeConfigAliasDeclaration{}
	for _, def := range List() {
		for _, alias := range def.RuntimeConfigAliases {
			out = append(out, RuntimeConfigAliasDeclaration{
				IntegrationName: def.Name,
				JSONKey:         alias.JSONKey,
				EnvKey:          alias.EnvKey,
				Description:     alias.Description,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IntegrationName == out[j].IntegrationName {
			return out[i].JSONKey < out[j].JSONKey
		}
		return out[i].IntegrationName < out[j].IntegrationName
	})
	return out
}

func BotBootstrapDeclarations() []BotBootstrapDeclaration {
	EnsureLoaded()
	definitions := List()
	out := []BotBootstrapDeclaration{}
	for _, def := range definitions {
		for idx, cfg := range def.BotBootstrapConfigs {
			out = append(out, BotBootstrapDeclaration{
				IntegrationName: def.Name,
				Index:           idx,
				Config:          cloneBotBootstrapConfig(cfg),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IntegrationName == out[j].IntegrationName {
			return out[i].Index < out[j].Index
		}
		return out[i].IntegrationName < out[j].IntegrationName
	})
	return out
}

func cloneBotBootstrapConfig(input extiface.BotBootstrapConfig) extiface.BotBootstrapConfig {
	out := input
	out.AdditionalOwners = append([]string(nil), input.AdditionalOwners...)
	out.AllowedModelBackends = append([]string(nil), input.AllowedModelBackends...)
	out.DefaultSharedConfig = cloneJSONMap(input.DefaultSharedConfig)
	return out
}

func cloneJSONMap(input map[string]interface{}) map[string]interface{} {
	if input == nil {
		return nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		out := map[string]interface{}{}
		for k, v := range input {
			out[k] = v
		}
		return out
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]interface{}{}
	}
	return out
}

func List() []extiface.Definition {
	EnsureLoaded()
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]extiface.Definition, 0, len(registry))
	for _, def := range registry {
		out = append(out, def)
	}
	return out
}

func Has(name string) bool {
	EnsureLoaded()
	registryMu.RLock()
	defer registryMu.RUnlock()
	canonical, _ := ResolveIntegrationNameAlias(name)
	_, ok := registry[canonical]
	return ok
}

// LabelsFor returns the effective, de-duplicated labels for an integration.
// Every compiled integration is labelled "core" when it belongs to the public
// `core-only` profile in integrations.yaml and "full" otherwise; the labels
// declared on the definition are merged on top.
func LabelsFor(def extiface.Definition) []string {
	profileLabel := "full"
	if _, isCore := coreOnlyIntegrationNames[normalizeIntegrationName(def.Name)]; isCore {
		profileLabel = "core"
	}
	out := make([]string, 0, len(def.Labels)+1)
	seen := map[string]struct{}{}
	for _, label := range append([]string{profileLabel}, def.Labels...) {
		trimmed := strings.TrimSpace(label)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

// SourceRepository returns the source repository declaration for an
// integration, if the build generated one. It lets the /integrations overview
// link back to the code that implements a model, route or function.
func SourceRepository(name string) (extgen.SourceRepository, bool) {
	key := normalizeIntegrationName(name)
	if src, ok := extgen.SourceRepositories[key]; ok {
		return src, true
	}
	// A few definitions append "_integration" to their manifest id (e.g. the
	// go-client integration registers as "go_client_integration"). Fall back to
	// the manifest id so those still resolve.
	if trimmed := strings.TrimSuffix(key, "_integration"); trimmed != key {
		if src, ok := extgen.SourceRepositories[trimmed]; ok {
			return src, true
		}
	}
	return extgen.SourceRepository{}, false
}

func Get(name string) (extiface.Definition, bool) {
	EnsureLoaded()
	registryMu.RLock()
	defer registryMu.RUnlock()
	canonical, _ := ResolveIntegrationNameAlias(name)
	def, ok := registry[canonical]
	return def, ok
}

func Call(name string, functionName string, ctx context.Context, payload map[string]interface{}) (interface{}, error) {
	EnsureLoaded()
	registryMu.RLock()
	defer registryMu.RUnlock()
	canonical, _ := ResolveIntegrationNameAlias(name)
	def, ok := registry[canonical]
	if !ok {
		return nil, fmt.Errorf("integration %q not registered", name)
	}
	fn, ok := def.Functions[strings.TrimSpace(functionName)]
	if !ok || fn == nil {
		return nil, fmt.Errorf("integration %q has no function %q", name, functionName)
	}
	if payload == nil {
		payload = map[string]interface{}{}
	}
	return fn(ctx, payload)
}

func RegisterRoutes(v1Private *http.ServeMux, root *http.ServeMux) {
	EnsureLoaded()
	for _, def := range List() {
		if def.RouteRegistrar != nil {
			def.RouteRegistrar(v1Private, root)
		}
		if def.ServerExtension == nil {
			continue
		}
		for _, route := range def.ServerExtension.Routes {
			pattern := strings.TrimSpace(route.Pattern)
			if pattern == "" || route.Handler == nil {
				continue
			}
			target := v1Private
			if route.Public {
				target = root
			}
			if target == nil {
				continue
			}
			target.HandleFunc(pattern, route.Handler)
		}
	}
}

// PublicRoutes returns the patterns of the public ServerExtension routes,
// sorted and de-duplicated. The router mounts each on the root mux without
// authentication; a build without such an integration returns an empty slice
// and mounts nothing, so core never names an integration.
func PublicRoutes() []string {
	EnsureLoaded()
	registryMu.RLock()
	defer registryMu.RUnlock()

	seen := map[string]struct{}{}
	for _, def := range registry {
		if def.ServerExtension == nil {
			continue
		}
		for _, route := range def.ServerExtension.Routes {
			pattern := strings.TrimSpace(route.Pattern)
			if pattern == "" || route.Handler == nil || !route.Public {
				continue
			}
			seen[pattern] = struct{}{}
		}
	}

	out := make([]string, 0, len(seen))
	for pattern := range seen {
		out = append(out, pattern)
	}
	sort.Strings(out)
	return out
}

func RegisterFrontendRoutes(root *http.ServeMux, wrapper func(http.Handler, bool) http.Handler) error {
	EnsureLoaded()
	if root == nil {
		return fmt.Errorf("root mux is required")
	}

	routeOwners := map[string]string{}
	for _, def := range List() {
		for _, frontendPage := range def.FrontendPages {
			frontendPage := frontendPage
			// A route ending in "/*" is a *subtree*: the same prerendered shell
			// serves every deeper path (used by preview namespaces such as
			// /landing/<variant>/<route>). http.ServeMux matches a subtree only
			// with a trailing slash, so normalise the pattern but keep one
			// ownership key for the logical route.
			routeKey := frontendPage.Route
			muxPattern := frontendPage.Route
			if strings.HasSuffix(routeKey, "/*") {
				routeKey = strings.TrimSuffix(routeKey, "/*")
				muxPattern = routeKey + "/"
			}
			if owner, exists := routeOwners[routeKey]; exists {
				return fmt.Errorf("duplicate integration frontend route %q from %q and %q", routeKey, owner, def.Name)
			}
			routeOwners[routeKey] = def.Name

			content, err := fs.ReadFile(def.FrontendAssets, frontendPage.AssetPath)
			if err != nil {
				return fmt.Errorf("integration %q frontend page %q failed to read asset %q: %w", def.Name, frontendPage.Route, frontendPage.AssetPath, err)
			}

			h := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(content)
			}))
			if wrapper != nil {
				h = wrapper(h, frontendPage.Public)
			}
			root.Handle(muxPattern, h)
		}

		for _, frontendDoc := range def.FrontendDocs {
			frontendDoc := frontendDoc
			if owner, exists := routeOwners[frontendDoc.Route]; exists {
				return fmt.Errorf("duplicate integration frontend route %q from %q and %q", frontendDoc.Route, owner, def.Name)
			}
			routeOwners[frontendDoc.Route] = def.Name

			content, err := fs.ReadFile(def.FrontendAssets, frontendDoc.AssetPath)
			if err != nil {
				return fmt.Errorf("integration %q frontend doc %q failed to read asset %q: %w", def.Name, frontendDoc.Route, frontendDoc.AssetPath, err)
			}

			h := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(content)
			}))
			if wrapper != nil {
				h = wrapper(h, frontendDoc.Public)
			}
			root.Handle(frontendDoc.Route, h)
		}

		for _, frontendRoute := range def.FrontendRoutes {
			frontendRoute := frontendRoute
			if owner, exists := routeOwners[frontendRoute.Route]; exists {
				return fmt.Errorf("duplicate integration frontend route %q from %q and %q", frontendRoute.Route, owner, def.Name)
			}
			routeOwners[frontendRoute.Route] = def.Name

			h := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				frontendRoute.Handler(w, r)
			}))
			if wrapper != nil {
				h = wrapper(h, frontendRoute.Public)
			}
			root.Handle(frontendRoute.Route, h)
		}
	}

	return nil
}

func AdditionalModels() []interface{} {
	EnsureLoaded()
	models := []interface{}{}
	for _, def := range List() {
		for _, provider := range def.ModelProviders {
			if provider == nil {
				continue
			}
			models = append(models, provider()...)
		}
		if def.ServerExtension != nil {
			for _, model := range def.ServerExtension.Models {
				if model == nil {
					continue
				}
				models = append(models, model)
			}
		}
	}
	return models
}

func AdditionalMigrations() []extiface.Migration {
	EnsureLoaded()
	migrations := []extiface.Migration{}
	for _, def := range List() {
		for _, migration := range def.Migrations {
			if migration.Run == nil {
				continue
			}
			migrations = append(migrations, migration)
		}
		if def.ServerExtension != nil {
			for _, migration := range def.ServerExtension.Migrations {
				if migration.Run == nil {
					continue
				}
				migrations = append(migrations, migration)
			}
		}
	}
	return migrations
}
