// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package beatconfig

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/elastic/cloud-on-k8s/v3/pkg/controller/common/settings"
)

var testModulesPath = []string{"metricbeat", "modules"}

func Test_moduleEntries(t *testing.T) {
	tests := []struct {
		name string
		raw  map[string]any
		path []string
		want []any
	}{
		{
			name: "entries at path",
			raw:  map[string]any{"metricbeat": map[string]any{"modules": []any{map[string]any{"module": "a"}}}},
			path: testModulesPath,
			want: []any{map[string]any{"module": "a"}},
		},
		{
			name: "missing path",
			raw:  map[string]any{"filebeat": map[string]any{}},
			path: testModulesPath,
			want: nil,
		},
		{
			name: "intermediate key is not a map",
			raw:  map[string]any{"metricbeat": "oops"},
			path: testModulesPath,
			want: nil,
		},
		{
			name: "value at path is not a list",
			raw:  map[string]any{"metricbeat": map[string]any{"modules": "oops"}},
			path: testModulesPath,
			want: nil,
		},
		{
			name: "nil raw",
			raw:  nil,
			path: testModulesPath,
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, moduleEntries(tt.raw, tt.path...))
		})
	}
}

func TestHasModule(t *testing.T) {
	withModules := func(modules ...any) *settings.CanonicalConfig {
		return settings.MustCanonicalConfig(map[string]any{"metricbeat": map[string]any{"modules": modules}})
	}
	tests := []struct {
		name       string
		moduleName string
		cfgs       []*settings.CanonicalConfig
		want       bool
	}{
		{
			name:       "module defined",
			moduleName: "a",
			cfgs:       []*settings.CanonicalConfig{withModules(map[string]any{"module": "a"})},
			want:       true,
		},
		{
			name:       "only other modules defined",
			moduleName: "a",
			cfgs:       []*settings.CanonicalConfig{withModules(map[string]any{"module": "b"})},
			want:       false,
		},
		{
			name:       "defined in a later config",
			moduleName: "a",
			cfgs:       []*settings.CanonicalConfig{withModules(map[string]any{"module": "b"}), withModules(map[string]any{"module": "a"})},
			want:       true,
		},
		{
			name:       "nil configs are skipped",
			moduleName: "a",
			cfgs:       []*settings.CanonicalConfig{nil, withModules(map[string]any{"module": "a"})},
			want:       true,
		},
		{
			name:       "no modules",
			moduleName: "a",
			cfgs:       []*settings.CanonicalConfig{settings.NewCanonicalConfig(), nil},
			want:       false,
		},
		{
			name:       "no configs",
			moduleName: "a",
			want:       false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, HasModule(tt.moduleName, testModulesPath, tt.cfgs...))
		})
	}
}

func TestUpdateModules(t *testing.T) {
	tests := []struct {
		name       string
		cfg        map[string]any
		moduleName string
		want       map[string]any
	}{
		{
			name: "only matching modules are updated",
			cfg: map[string]any{
				"other": "kept",
				"metricbeat": map[string]any{"modules": []any{
					map[string]any{"module": "a", "period": "10s"},
					map[string]any{"module": "b", "period": "10s"},
					map[string]any{"module": "a", "period": "1m"},
				}},
			},
			moduleName: "a",
			want: map[string]any{
				"other": "kept",
				"metricbeat": map[string]any{"modules": []any{
					map[string]any{"module": "a", "period": "10s", "updated": true},
					map[string]any{"module": "b", "period": "10s"},
					map[string]any{"module": "a", "period": "1m", "updated": true},
				}},
			},
		},
		{
			name:       "no modules: config unchanged",
			cfg:        map[string]any{"other": "kept"},
			moduleName: "a",
			want:       map[string]any{"other": "kept"},
		},
		{
			name: "no matching module: config unchanged",
			cfg: map[string]any{
				"metricbeat": map[string]any{"modules": []any{map[string]any{"module": "b"}}},
			},
			moduleName: "a",
			want: map[string]any{
				"metricbeat": map[string]any{"modules": []any{map[string]any{"module": "b"}}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := UpdateModules(settings.MustCanonicalConfig(tt.cfg), testModulesPath, tt.moduleName, func(module map[string]any) {
				module["updated"] = true
			})
			require.NoError(t, err)
			require.Equal(t, settings.MustCanonicalConfig(tt.want), got)
		})
	}
}

func TestMergeModules(t *testing.T) {
	baseModule := func() map[string]any {
		return map[string]any{
			"module":     "a",
			"period":     "10s",
			"metricsets": []any{"one", "two"},
			"xpack":      map[string]any{"enabled": true},
			"hosts":      []any{"https://operator:9200"},
			"password":   "operator",
			"audit":      map[string]any{"enabled": true, "var": map[string]any{"paths": []any{"/base/a.json", "/base/b.json"}}},
			"server":     map[string]any{"enabled": true},
		}
	}
	withModules := func(modules ...any) map[string]any {
		return map[string]any{"other": "kept", "list": []any{"base"}, "metricbeat": map[string]any{"modules": modules}}
	}
	protected := []string{"hosts", "password", "ssl"}

	tests := []struct {
		name string
		base map[string]any
		user map[string]any
		want map[string]any
	}{
		{
			name: "user entry is merged into the base entry: maps merged, lists and scalars replaced",
			base: withModules(baseModule()),
			user: withModules(map[string]any{
				"module":     "a",
				"period":     "1m",
				"metricsets": []any{"one"},
				"audit":      map[string]any{"var": map[string]any{"paths": []any{"/user/audit.json"}}, "input": map[string]any{"index": "audit"}},
			}),
			want: func() map[string]any {
				m := baseModule()
				m["period"] = "1m"
				m["metricsets"] = []any{"one"}
				m["audit"] = map[string]any{
					"enabled": true,
					"var":     map[string]any{"paths": []any{"/user/audit.json"}},
					"input":   map[string]any{"index": "audit"},
				}
				cfg := withModules(m)
				cfg["list"] = []any{"base", "base"}
				return cfg
			}(),
		},
		{
			name: "a fileset is disabled with enabled: false, the others are kept",
			base: withModules(baseModule()),
			user: withModules(map[string]any{"module": "a", "server": map[string]any{"enabled": false}}),
			want: func() map[string]any {
				m := baseModule()
				m["server"] = map[string]any{"enabled": false}
				cfg := withModules(m)
				cfg["list"] = []any{"base", "base"}
				return cfg
			}(),
		},
		{
			name: "entry for another module is appended",
			base: withModules(baseModule()),
			user: withModules(map[string]any{"module": "b", "period": "30s"}),
			want: func() map[string]any {
				cfg := withModules(baseModule(), map[string]any{"module": "b", "period": "30s"})
				cfg["list"] = []any{"base", "base"}
				return cfg
			}(),
		},
		{
			name: "merged and appended entries together",
			base: withModules(baseModule()),
			user: withModules(map[string]any{"module": "b"}, map[string]any{"module": "a", "period": "1m"}),
			want: func() map[string]any {
				m := baseModule()
				m["period"] = "1m"
				cfg := withModules(m, map[string]any{"module": "b"})
				cfg["list"] = []any{"base", "base"}
				return cfg
			}(),
		},
		{
			name: "several user entries for a module the base config does not have are all appended",
			base: withModules(baseModule()),
			user: withModules(map[string]any{"module": "b", "period": "1m"}, map[string]any{"module": "b", "period": "1h"}),
			want: func() map[string]any {
				cfg := withModules(baseModule(), map[string]any{"module": "b", "period": "1m"}, map[string]any{"module": "b", "period": "1h"})
				cfg["list"] = []any{"base", "base"}
				return cfg
			}(),
		},
		{
			name: "one entry for each of several modules the base config has",
			base: withModules(baseModule(), map[string]any{"module": "c", "period": "10s"}),
			user: withModules(map[string]any{"module": "c", "period": "1m"}, map[string]any{"module": "a", "period": "5m"}),
			want: func() map[string]any {
				a := baseModule()
				a["period"] = "5m"
				cfg := withModules(a, map[string]any{"module": "c", "period": "1m"})
				cfg["list"] = []any{"base", "base"}
				return cfg
			}(),
		},
		{
			name: "null values in the user entry are ignored, at the top level of the entry or nested",
			base: withModules(baseModule()),
			user: withModules(map[string]any{
				"module": "a",
				"period": nil,
				"xpack":  nil,
				"server": nil,
				"audit":  map[string]any{"var": nil, "enabled": false},
			}),
			want: func() map[string]any {
				m := baseModule()
				m["audit"] = map[string]any{"enabled": false, "var": map[string]any{"paths": []any{"/base/a.json", "/base/b.json"}}}
				cfg := withModules(m)
				cfg["list"] = []any{"base", "base"}
				return cfg
			}(),
		},
		{
			name: "modules is null: base entries kept",
			base: withModules(baseModule()),
			user: map[string]any{"metricbeat": map[string]any{"modules": nil}},
			want: withModules(baseModule()),
		},
		{
			name: "no modules in the user config: regular merge",
			base: withModules(baseModule()),
			user: map[string]any{"other": "user", "list": []any{"user"}},
			want: func() map[string]any {
				cfg := withModules(baseModule())
				cfg["other"] = "user"
				cfg["list"] = []any{"base", "user"}
				return cfg
			}(),
		},
		{
			name: "no modules in the base config: the user entries are appended",
			base: map[string]any{"other": "kept"},
			user: withModules(map[string]any{"module": "a"}),
			want: map[string]any{"other": "kept", "list": []any{"base"}, "metricbeat": map[string]any{"modules": []any{map[string]any{"module": "a"}}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := MergeModules(settings.MustCanonicalConfig(tt.base), settings.MustCanonicalConfig(tt.user), testModulesPath, protected)
			require.NoError(t, err)
			require.Equal(t, settings.MustCanonicalConfig(tt.want), got)
		})
	}

	t.Run("nil user config: base unchanged", func(t *testing.T) {
		base := settings.MustCanonicalConfig(withModules(baseModule()))
		got, err := MergeModules(base, nil, testModulesPath, protected)
		require.NoError(t, err)
		require.Equal(t, settings.MustCanonicalConfig(withModules(baseModule())), got)
	})
}

func TestMergeModules_errors(t *testing.T) {
	withModules := func(modules ...any) map[string]any {
		return map[string]any{"metricbeat": map[string]any{"modules": modules}}
	}
	tests := []struct {
		name    string
		base    map[string]any
		user    map[string]any
		wantErr string
	}{
		{
			name:    "two user entries for a module the base config has",
			base:    withModules(map[string]any{"module": "a", "period": "10s"}),
			user:    withModules(map[string]any{"module": "a", "period": "1m"}, map[string]any{"module": "a", "period": "1h"}),
			wantErr: `metricbeat.modules: several entries for the module a, which is already configured: at most one is allowed, and it is merged into the existing one`,
		},
		{
			name:    "the entries do not have to be next to each other",
			base:    withModules(map[string]any{"module": "a"}, map[string]any{"module": "b"}),
			user:    withModules(map[string]any{"module": "a"}, map[string]any{"module": "b"}, map[string]any{"module": "a"}),
			wantErr: `several entries for the module a`,
		},
		{
			name:    "protected keys in the entry of a module the base config has",
			base:    withModules(map[string]any{"module": "a", "hosts": []any{"https://operator:9200"}}),
			user:    withModules(map[string]any{"module": "a", "password": "user", "hosts": []any{"https://user:9200"}, "period": "1m"}),
			wantErr: `metricbeat.modules: the entry for the module a, which is already configured, cannot set hosts, password: they are managed by the operator`,
		},
		{
			name:    "protected keys written in dotted form",
			base:    withModules(map[string]any{"module": "a"}),
			user:    withModules(map[string]any{"module": "a", "ssl.verification_mode": "none"}),
			wantErr: `cannot set ssl`,
		},
		{
			name: "protected keys in the entry of a module the base config does not have",
			base: withModules(map[string]any{"module": "a"}),
			user: withModules(map[string]any{"module": "b", "hosts": []any{"https://user:9200"}, "ssl.verification_mode": "none"}),
		},
		{
			name: "two entries for a module the base config does not have",
			base: withModules(map[string]any{"module": "a"}),
			user: withModules(map[string]any{"module": "b"}, map[string]any{"module": "b"}),
		},
		{
			name: "one entry for each module",
			base: withModules(map[string]any{"module": "a"}, map[string]any{"module": "b"}),
			user: withModules(map[string]any{"module": "a"}, map[string]any{"module": "b"}),
		},
		{
			name:    "modules is a map, the leading dash of the entry is missing",
			base:    withModules(map[string]any{"module": "a"}),
			user:    map[string]any{"metricbeat": map[string]any{"modules": map[string]any{"module": "a", "period": "1m"}}},
			wantErr: "metricbeat.modules: must be a list of modules",
		},
		{
			name:    "modules is a scalar",
			base:    withModules(map[string]any{"module": "a"}),
			user:    map[string]any{"metricbeat": map[string]any{"modules": "oops"}},
			wantErr: "metricbeat.modules: must be a list of modules",
		},
		{
			name:    "the parent of modules is a scalar",
			base:    withModules(map[string]any{"module": "a"}),
			user:    map[string]any{"metricbeat": "oops"},
			wantErr: "metricbeat: must be a map",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := MergeModules(settings.MustCanonicalConfig(tt.base), settings.MustCanonicalConfig(tt.user), testModulesPath, []string{"hosts", "password", "ssl"})

			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			require.Contains(t, gotErr, tt.wantErr)
			require.Equal(t, tt.wantErr == "", gotErr == "")
			_, duplicate := errors.AsType[*DuplicateModuleError](err)
			_, protected := errors.AsType[*ProtectedModuleKeysError](err)
			_, invalid := errors.AsType[*InvalidModulesError](err)
			require.Equal(t, tt.wantErr != "", duplicate || protected || invalid)
		})
	}
}

func TestValidateModuleEntries(t *testing.T) {
	withModules := func(modules ...any) map[string]any {
		return map[string]any{"metricbeat": map[string]any{"modules": modules}}
	}
	managed := []string{"a", "b"}
	tests := []struct {
		name    string
		user    *settings.CanonicalConfig
		wantErr string
	}{
		{
			name: "no user config",
		},
		{
			name: "no modules",
			user: settings.MustCanonicalConfig(map[string]any{"processors": []any{}}),
		},
		{
			name: "one entry for each managed module, without protected keys",
			user: settings.MustCanonicalConfig(withModules(map[string]any{"module": "a", "period": "1m"}, map[string]any{"module": "b"})),
		},
		{
			name:    "two entries for a managed module",
			user:    settings.MustCanonicalConfig(withModules(map[string]any{"module": "a"}, map[string]any{"module": "b"}, map[string]any{"module": "a"})),
			wantErr: `metricbeat.modules: several entries for the module a, which is already configured: at most one is allowed, and it is merged into the existing one`,
		},
		{
			name:    "protected keys in the entry of a managed module, dotted form included",
			user:    settings.MustCanonicalConfig(withModules(map[string]any{"module": "b", "password": "user", "ssl.verification_mode": "none"})),
			wantErr: `metricbeat.modules: the entry for the module b, which is already configured, cannot set password, ssl: they are managed by the operator`,
		},
		{
			name:    "modules is a map",
			user:    settings.MustCanonicalConfig(map[string]any{"metricbeat": map[string]any{"modules": map[string]any{"module": "a"}}}),
			wantErr: `metricbeat.modules: must be a list of modules`,
		},
		{
			name:    "modules is a scalar",
			user:    settings.MustCanonicalConfig(map[string]any{"metricbeat": map[string]any{"modules": "oops"}}),
			wantErr: `metricbeat.modules: must be a list of modules`,
		},
		{
			name: "modules is null",
			user: settings.MustCanonicalConfig(map[string]any{"metricbeat": map[string]any{"modules": nil}}),
		},
		{
			name: "protected keys and several entries for a module that is not managed",
			user: settings.MustCanonicalConfig(withModules(map[string]any{"module": "c", "hosts": []any{"https://user:9200"}}, map[string]any{"module": "c"})),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateModuleEntries(tt.user, testModulesPath, managed, []string{"hosts", "password", "ssl"})

			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			require.Equal(t, tt.wantErr, gotErr)
		})
	}
}
