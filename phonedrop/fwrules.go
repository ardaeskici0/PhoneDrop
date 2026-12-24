package main

import "strings"

// Windows keeps its firewall rules in the registry as text, for example
//   v2.31|Action=Allow|Active=TRUE|Dir=In|Profile=Private|App=C:\\...\\PhoneDrop.exe|Name=...|
// Reading that is instant and exact. Asking netsh meant starting a program each time, and its
// answer garbled letters such as ş, ğ and ı in the path, so PhoneDrop could think its rule was missing.

// firewallLetsUsIn looks through all rules for ours, and for a rule that blocks this program
// (Windows adds one when someone clicks Cancel in its firewall prompt); a block always wins.
func firewallLetsUsIn(rules []string, exe string) bool {
	allowed := false
	for _, r := range rules {
		f := map[string]string{}
		for _, part := range strings.Split(r, "|") {
			if k, v, ok := strings.Cut(part, "="); ok {
				if k == "Profile" {
					f[k] += v + ","
				} else {
					f[k] = v
				}
			}
		}
		if !strings.EqualFold(f["App"], exe) || !strings.EqualFold(f["Active"], "TRUE") || !strings.EqualFold(f["Dir"], "In") {
			continue
		}
		private := f["Profile"] == "" || strings.Contains(f["Profile"], "Private")
		switch {
		case strings.EqualFold(f["Action"], "Block") && private:
			return false
		case strings.EqualFold(f["Action"], "Allow") && private && f["Name"] == fwRule:
			allowed = true
		}
	}
	return allowed
}

const fwRule = "PhoneDrop (phone access, private networks)"
