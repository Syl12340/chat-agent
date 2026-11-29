package webscript

import "encoding/json"

// Schema is the tool's parameter document.
//
// It is deliberately flat and permissive in one place and strict everywhere else: a
// step is an object because the parameter validator this project uses has no oneOf,
// so "url for page.open, ref for page.follow" cannot be expressed as a schema. The
// handler therefore validates steps, and ParseRequest rejects a field name that is
// not one of the known ones, so a typo fails instead of being ignored as an extra
// property.
//
// The description carries only what a caller needs in order to decide to call this
// tool. The step list, the chaining rules and the error codes are one action=help
// away, which is how a twenty-one-operation SDK stays one catalog entry.
func Schema() json.RawMessage { return json.RawMessage(schema) }

const schema = `{` +
	`"type":"object",` +
	`"properties":{` +
	`"action":{"type":"string","enum":["run","help","status","cancel"],` +
	`"description":"run (default) executes steps. help returns the step list, chaining rules, error codes or the security boundary. status returns the recorded state or result of one operation_id. cancel asks a running plan to stop at its next step."},` +
	`"steps":{"type":"array","minItems":1,"maxItems":24,"items":{"type":"object","additionalProperties":true},` +
	`"description":"The plan: an ordered list of steps. Each step is one host action such as {\"op\":\"page.open\",\"url\":\"https://example.com/\",\"as\":\"home\"}. A step names its result with as, and later steps read it with from. Ops: web.search, web.info, page.open, page.use, page.outline, page.content, page.links, page.table, page.find, page.follow, locator.query, data.filter, data.sort, data.project, data.take, data.count, artifacts.export, artifacts.list, workspace.read, workspace.list, state.set. Ask for action=help, topic=ops for each op's fields, and topic=plan for the budgets."},` +
	`"state":{"type":"object","additionalProperties":true,` +
	`"description":"Your own JSON carried between calls and echoed back with state_sha256. Keep identifiers, page ids and cursors here; put bulk data in an export and keep its path. Aliases and page objects do not survive a call, the page_id does."},` +
	`"operation_id":{"type":"string","minLength":3,"maxLength":80,` +
	`"description":"An operation this tool returned. Pass it with action=status or action=cancel, or pass it to action=run to ask for the recorded result of that same plan instead of running it a second time - which is what a reconnect needs."},` +
	`"background":{"type":"boolean",` +
	`"description":"Run the plan as a job and return its operation_id immediately. Use it for plans that would outlive one tool call, then poll action=status. Never start the same plan twice while it is running."},` +
	`"deadline_seconds":{"type":"integer","minimum":1,"maximum":120,` +
	`"description":"Optional wall-clock budget for the plan. The host may apply a smaller one."},` +
	`"target":{"type":"string","enum":["static","auto","browser"],` +
	`"description":"Which backend to use. static (default) is the host's HTTPS reader; auto picks the best available backend, which today is static; browser is reserved for a dynamic backend and fails closed with BROWSER_UNAVAILABLE because this host has none."},` +
	`"topic":{"type":"string","maxLength":32,` +
	`"description":"For action=help: overview (default), ops, plan, errors or security."},` +
	`"continue_on_error":{"type":"boolean",` +
	`"description":"Keep going after a failed step and report status=partial. The failure is still reported and the failed step's alias is not set."}` +
	`},` +
	`"additionalProperties":false` +
	`}`
