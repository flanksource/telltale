// The deployment's own rules, for every server. No server's policy can permit what they forbid.

@id("no-branches")
forbid (principal is Workload, action, resource)
when { principal.issuer == "github" }
unless { principal.hasTag("ref") && principal.getTag("ref") == "refs/heads/main" };

@id("no-profiles")
forbid (principal, action == Action::"browser-use/list_browser_profiles", resource);
