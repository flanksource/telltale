// Two apps of one organization, each deployed by its own workflow.
@id("app-deploys")
permit (
  principal,
  action in [Action::"worker:read", Action::"worker:upload-assets", Action::"worker:upload", Action::"worker:replace", Action::"worker:deploy", Action::"worker:configure", Action::"worker:schedule", Action::"worker:set-domains"],
  resource == Worker::"app"
)
when {
  context.repository_owner_id == "1" &&
  context.repository_id == "10" &&
  context.ref == "refs/heads/main" &&
  context.workflow_ref == "acme/app/.github/workflows/deploy.yml@refs/heads/main" &&
  context.environment == "production" &&
  ["d1:8dd73741-d5a8-491d-b9ab-7dd272b89cb8", "r2:files", "images"].containsAll(context.attachments) &&
  ["app.example.com"].containsAll(context.hostnames)
};

@id("app-database")
permit (principal, action == Action::"d1:query", resource == D1Database::"8dd73741-d5a8-491d-b9ab-7dd272b89cb8")
when { context.repository_owner_id == "1" && context.repository_id == "10" && context.ref == "refs/heads/main" && context.environment == "production" };

@id("app-files")
permit (principal, action in [Action::"r2:read", Action::"r2:put"], resource == Bucket::"files")
when {
  context.repository_owner_id == "1" && context.repository_id == "10" && context.ref == "refs/heads/main" &&
  (!(context has key) || context.key like "releases/*")
};

@id("app-lookups")
permit (principal, action in [Action::"account:list-workers", Action::"account:read-subdomain", Action::"zone:find", Action::"zone:read-routes"], resource)
when { context.repository_owner_id == "1" && context.repository_id == "10" && context.ref == "refs/heads/main" };

@id("no-pull-requests")
forbid (principal, action, resource)
when { context.event_name == "pull_request" || context.event_name == "pull_request_target" };
