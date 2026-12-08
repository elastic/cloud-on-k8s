// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package beatconfig

import (
	"fmt"
	"slices"
	"strings"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
)

// moduleKey is the key identifying the module an entry configures, e.g. `module: elasticsearch`.
const moduleKey = "module"

// moduleEntries returns the list found at path in raw, or nil if the path does not exist or is not a list.
// The returned entries are references into raw, so mutating them mutates raw.
func moduleEntries(raw map[string]any, path ...string) []any {
	parent, ok := moduleParent(raw, path...)
	if !ok {
		return nil
	}
	entries, _ := parent[path[len(path)-1]].([]any)
	return entries
}

// moduleParent returns the map holding the last element of path in raw, or false if path is empty or goes through a
// value that is not a map.
func moduleParent(raw map[string]any, path ...string) (map[string]any, bool) {
	if len(path) == 0 {
		return nil, false
	}
	current := raw
	for _, key := range path[:len(path)-1] {
		next, ok := current[key].(map[string]any)
		if !ok {
			return nil, false
		}
		current = next
	}
	return current, current != nil
}

// HasModule reports whether any of the given configs defines, in the list at path, at least one entry whose
// `module` is moduleName. Nil configs are skipped.
func HasModule(moduleName string, path []string, cfgs ...*settings.CanonicalConfig) bool {
	for _, cfg := range cfgs {
		if cfg == nil {
			continue
		}
		var raw map[string]any
		if err := cfg.Unpack(&raw); err != nil {
			continue
		}
		for _, entry := range moduleEntries(raw, path...) {
			if mod, ok := entry.(map[string]any); ok && mod[moduleKey] == moduleName {
				return true
			}
		}
	}
	return false
}

// UpdateModules calls fn on every entry of the list at path whose `module` is moduleName, and returns a config
// built from the updated data. fn may mutate the entry in place.
func UpdateModules(cfg *settings.CanonicalConfig, path []string, moduleName string, fn func(module map[string]any)) (*settings.CanonicalConfig, error) {
	var raw map[string]any
	if err := cfg.Unpack(&raw); err != nil {
		return nil, fmt.Errorf("while unpacking config: %w", err)
	}
	for _, entry := range moduleEntries(raw, path...) {
		if mod, ok := entry.(map[string]any); ok && mod[moduleKey] == moduleName {
			fn(mod)
		}
	}
	return settings.NewCanonicalConfigFrom(raw)
}

// InvalidModulesError is returned by MergeModules and ValidateModuleEntries when the user config has a value that is
// not a list at the path of the modules, such as a map when the leading `-` of the first entry is forgotten, or a value
// that is not a map in one of its parents.
type InvalidModulesError struct {
	// Path is the path of the invalid value.
	Path string
	// Expected describes what the value must be.
	Expected string
}

func (e *InvalidModulesError) Error() string {
	return fmt.Sprintf("%s: must be %s", e.Path, e.Expected)
}

// checkModulesPath returns an InvalidModulesError if the value at path in raw is set and is not a list, or if a parent
// of it is set and is not a map. A null value is accepted, as merging ignores it.
func checkModulesPath(raw map[string]any, path []string) error {
	var current any = raw
	for i, key := range path {
		m, ok := current.(map[string]any)
		if !ok {
			return &InvalidModulesError{Path: strings.Join(path[:i], "."), Expected: "a map"}
		}
		current = m[key]
		if current == nil {
			return nil
		}
	}
	if _, ok := current.([]any); !ok {
		return &InvalidModulesError{Path: strings.Join(path, "."), Expected: "a list of modules"}
	}
	return nil
}

// DuplicateModuleError is returned by MergeModules and ValidateModuleEntries when the user config has several entries
// for a module the operator configures: they cannot all be merged into the operator's entry.
type DuplicateModuleError struct {
	// Path is the path of the list of modules.
	Path string
	// Module is the name of the module.
	Module string
}

func (e *DuplicateModuleError) Error() string {
	return fmt.Sprintf("%s: several entries for the module %s, which is already configured: at most one is allowed, "+
		"and it is merged into the existing one", e.Path, e.Module)
}

// ProtectedModuleKeysError is returned by MergeModules and ValidateModuleEntries when the user entry for a module the
// operator configures sets some of its protected keys.
type ProtectedModuleKeysError struct {
	// Path is the path of the list of modules.
	Path string
	// Module is the name of the module.
	Module string
	// Keys are the protected keys set by the user entry, sorted.
	Keys []string
}

func (e *ProtectedModuleKeysError) Error() string {
	return fmt.Sprintf("%s: the entry for the module %s, which is already configured, cannot set %s: they are managed by the operator",
		e.Path, e.Module, strings.Join(e.Keys, ", "))
}

// MergeModules merges user into base like base.MergeWith(user), except for the list of modules at path: a user entry
// for a module the base config already has is merged into the base entry instead of being appended. Inside that entry,
// maps are merged key by key, null values are ignored, any other value, lists included, is replaced. At most one user
// entry is allowed per module the base config has, and it cannot set the protectedKeys. Entries for other modules are
// appended.
// The base config is expected to have at most one entry per module: a user entry is only merged into the first base
// entry for its module.
func MergeModules(base, user *settings.CanonicalConfig, path []string, protectedKeys []string) (*settings.CanonicalConfig, error) {
	if user == nil {
		return base, nil
	}
	var baseRaw, userRaw map[string]any
	if err := base.Unpack(&baseRaw); err != nil {
		return nil, fmt.Errorf("while unpacking config: %w", err)
	}
	if err := user.Unpack(&userRaw); err != nil {
		return nil, fmt.Errorf("while unpacking user config: %w", err)
	}

	if err := checkModulesPath(userRaw, path); err != nil {
		return nil, err
	}
	userEntries := moduleEntries(userRaw, path...)
	baseEntries := moduleEntries(baseRaw, path...)
	inBase := func(name string) bool { return findModule(baseEntries, name) != nil }
	if err := validateModuleEntries(userEntries, path, inBase, protectedKeys); err != nil {
		return nil, err
	}
	remaining := make([]any, 0, len(userEntries))
	for _, userEntry := range userEntries {
		userModule, name, ok := moduleEntry(userEntry)
		if !ok {
			remaining = append(remaining, userEntry)
			continue
		}
		baseModule := findModule(baseEntries, name)
		if baseModule == nil {
			remaining = append(remaining, userEntry)
			continue
		}
		mergeReplacingLists(baseModule, userModule)
	}

	// the entries merged into the base ones must not be appended too
	if len(remaining) != len(userEntries) {
		parent, _ := moduleParent(userRaw, path...)
		if len(remaining) == 0 {
			delete(parent, path[len(path)-1])
		} else {
			parent[path[len(path)-1]] = remaining
		}
	}

	mergedConfig, err := settings.NewCanonicalConfigFrom(baseRaw)
	if err != nil {
		return nil, err
	}
	userRest, err := settings.NewCanonicalConfigFrom(userRaw)
	if err != nil {
		return nil, err
	}
	if err := mergedConfig.MergeWith(userRest); err != nil {
		return nil, err
	}
	return mergedConfig, nil
}

// ValidateModuleEntries returns the error MergeModules would return when merging user into a base config that has an
// entry for each of the managedModules in the list at path. The error is a DuplicateModuleError, a
// ProtectedModuleKeysError or an InvalidModulesError.
func ValidateModuleEntries(user *settings.CanonicalConfig, path []string, managedModules []string, protectedKeys []string) error {
	if user == nil {
		return nil
	}
	var raw map[string]any
	if err := user.Unpack(&raw); err != nil {
		return fmt.Errorf("while unpacking user config: %w", err)
	}
	if err := checkModulesPath(raw, path); err != nil {
		return err
	}
	isManaged := func(name string) bool { return slices.Contains(managedModules, name) }
	return validateModuleEntries(moduleEntries(raw, path...), path, isManaged, protectedKeys)
}

// validateModuleEntries checks the user entries of the modules for which isManaged returns true: at most one entry is
// allowed per module, and it cannot set the protectedKeys.
func validateModuleEntries(entries []any, path []string, isManaged func(name string) bool, protectedKeys []string) error {
	seen := map[string]bool{}
	for _, entry := range entries {
		module, name, ok := moduleEntry(entry)
		if !ok || !isManaged(name) {
			continue
		}
		if seen[name] {
			return &DuplicateModuleError{Path: strings.Join(path, "."), Module: name}
		}
		seen[name] = true
		if keys := setKeys(module, protectedKeys); len(keys) > 0 {
			return &ProtectedModuleKeysError{Path: strings.Join(path, "."), Module: name, Keys: keys}
		}
	}
	return nil
}

// moduleEntry returns the entry as a map and the name of the module it configures, or false if the entry is not a map
// or does not have a module name.
func moduleEntry(entry any) (map[string]any, string, bool) {
	module, ok := entry.(map[string]any)
	if !ok {
		return nil, "", false
	}
	name, ok := module[moduleKey].(string)
	return module, name, ok && name != ""
}

// findModule returns the first entry whose `module` is name, or nil.
func findModule(entries []any, name string) map[string]any {
	for _, entry := range entries {
		if module, entryName, ok := moduleEntry(entry); ok && entryName == name {
			return module
		}
	}
	return nil
}

// mergeReplacingLists merges src into dst: maps are merged key by key, any other value of src replaces the one of dst.
// Null values of src are ignored, as when merging outside of the modules, so that a key left empty, such as a fileset
// whose settings are all commented out, does not remove the settings of dst.
func mergeReplacingLists(dst, src map[string]any) {
	for key, srcValue := range src {
		if srcValue == nil {
			continue
		}
		if srcMap, ok := srcValue.(map[string]any); ok {
			if dstMap, ok := dst[key].(map[string]any); ok {
				mergeReplacingLists(dstMap, srcMap)
				continue
			}
		}
		dst[key] = srcValue
	}
}

// setKeys returns the keys that are set in m, sorted.
func setKeys(m map[string]any, keys []string) []string {
	var found []string
	for _, key := range keys {
		if _, ok := m[key]; ok {
			found = append(found, key)
		}
	}
	slices.Sort(found)
	return found
}
