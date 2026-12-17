// Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
// or more contributor license agreements. Licensed under the Elastic License 2.0;
// you may not use this file except in compliance with the Elastic License 2.0.

package test

import (
	"regexp"
)

// beatModuleRegexp matches the `- module: <name>` lines of a Beat configuration.
var beatModuleRegexp = regexp.MustCompile(`(?m)^\s*-\s*module:\s*(\S+)\s*$`)

// BeatModules returns the names of the modules configured in a Beat configuration, in order. It reads the raw text, so
// that it also works on configuration templates that are not valid YAML before rendering.
func BeatModules(config string) []string {
	matches := beatModuleRegexp.FindAllStringSubmatch(config, -1)
	modules := make([]string, 0, len(matches))
	for _, match := range matches {
		modules = append(modules, match[1])
	}
	return modules
}
