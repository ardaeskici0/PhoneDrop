//go:build !windows

package main

func firewallRuleMissing() bool          { return false }
func networkKind() string                { return "" }
func fixFirewall(makePrivate bool) error { return nil }
func runSetupNetwork(args []string)      {}

func pickFolder(current string) (string, error) { return "", nil }
