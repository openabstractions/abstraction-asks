# abstraction-asks

*For applications that need a person's answer. Operators answer through the
[asks operator client](#operator-answering-and-history).*

Asks is OA's shared service for requests to a person and their answers. An
application requests a right, asks the person to choose between its own
options, or posts a notification. The service keeps each request and its answer
after the application exits.

**What's new here:** A request and its answer survive process exit and
reconnection. OA words and shows permission requests; the application keeps
its own UI for ordinary choices.

## Example

```go
permission, err := facade.Discover().ResolveAsksPermission(ctx, facade.Requirements{})
selection := asks.PermissionSelection{
	Permission: asks.PermissionKey{Action: "abstraction.inference/complete", ResourceProfile: "abstraction.rights/legacy-exact-string@1"},
	Selector:   asks.ResourceSelector{Kind: asks.ResourceSelectorKindOne, Target: []byte("host:openrouter")},
}
obs, err := permission.RequestContext(ctx, asks.PermissionIntent{RequestKey: "chat-openrouter", Selection: &selection})
// obs.Outcome reads permitted, denied or pending; ObserveQuestionContext waits on obs.Answer.ID.
```

The full program, with error handling and the wait loop, is in [Request a right](#request-a-right).

## Use the runtime

Install the runtime first: https://openabstractions.org/adopt.html. It owns the
question book and exposes the authorized operator over local IPC. Use the
runtime command to inspect and answer questions:

    openabstractions questions pending
    openabstractions questions answer 0da747 once
    openabstractions questions permissions

`pending` and `answer` resolve `abstraction.asks/operator@1`, whose list
holds ordinary questions. `permissions` resolves
`abstraction.asks/permission-operator@1` and lists pending typed permission
requests; the person answers those in the OA permission dialog or the Panel.
The runtime checks the calling program's operator authority.
`openabstractions questions --help` shows the supported options and answer
outcomes.

## Use from an application

An application reaches the person in three ways. It requests a right through
`abstraction.asks/permission@1`, and OA words and shows the question. It asks
the person to choose between its own options through
`abstraction.asks/application@2`. It posts a notification through
`abstraction.asks/notification@1`. The installed runtime's account-wide
defaults `ask` (`abstraction.asks/question.ask`) and `notify`
(`abstraction.asks/notification.post`) are on after a fresh install (rights
[README](https://github.com/openabstractions/abstraction-rights/blob/main/README.md), "Defaults for all apps"). An
application of the person's own account needs no rule of its own for choices
or notifications. A right request needs no ask rule.

When the asks service cannot be resolved, each `ResolveAsks…` call fails the
way any capability resolution fails. The calling application then decides
what happens next.

### Request a right

`ResolveAsksPermission` binds `permission@1`. `RequestContext` names the right
the application needs. A right already granted reads `permitted`, and a block
reads `denied`; neither asks anything. Otherwise the runtime raises the same
first-use question a refused call would raise and returns `pending` with its
id. `ObserveQuestionContext` waits for the person's answer. An Allow writes a
lasting rule, and the observation reads `permitted` once that rule stands.
The application then retries the call it needed the right for, once.

```go
package main

import (
	"context"
	"log"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go/client"
	facade "github.com/openabstractions/abstraction-facade/go"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	permission, err := facade.Discover().ResolveAsksPermission(ctx, facade.Requirements{})
	if err != nil {
		log.Fatal(err)
	}
	// Send model requests to the hosted server the router lists as openrouter.
	selection := asks.PermissionSelection{
		Permission: asks.PermissionKey{Action: "abstraction.inference/complete", ResourceProfile: "abstraction.rights/legacy-exact-string@1"},
		Selector:   asks.ResourceSelector{Kind: asks.ResourceSelectorKindOne, Target: []byte("host:openrouter")},
	}
	obs, err := permission.RequestContext(ctx, asks.PermissionIntent{RequestKey: "chat-openrouter", Selection: &selection})
	if err != nil {
		log.Fatal(err)
	}
	for waiting(obs) {
		pending, err := permission.ObserveQuestionContext(ctx, obs.Answer.ID, 30000)
		if err != nil {
			log.Fatal(err)
		}
		obs = pending.Observation
	}
	switch {
	case obs.Outcome == asks.PermissionOutcomePermitted:
		log.Println("allowed: retry the inference call once")
	case obs.Answer != nil:
		log.Println("the person answered", obs.Answer.Option)
	default:
		log.Println("not allowed:", obs.Outcome)
	}
}

// waiting is true while the question is open, and after an Allow until its
// rule stands.
func waiting(obs asks.PermissionObservation) bool {
	if obs.Answer == nil {
		return false
	}
	return obs.Outcome == asks.PermissionOutcomePending ||
		obs.Outcome == asks.PermissionOutcomeAnswered && obs.Answer.Option == "allow"
}
```

The served first-use rights are listed under ASK-A14 in
[CONTRACT.md](CONTRACT.md): inference on a listed host, model lookup on a
listed registry, job submission of a known kind and the content profiles.
Any other target reads `invalid`. A refused service call names the same
question in its `rights:question_pending` word, and `ObserveQuestionContext`
waits on that id as well. Selection kinds and size bounds are in
[typed permission requests](CONTRACT.md#typed-permission-requests).

### Ask the person to choose

`ResolveAsksApplicationV2` binds `application@2`. The application writes the title
and up to three options. OA shows them in a native popup that names the
application, and the application may also show them in its own window and
record the person's pick with `AnswerContext`. The service keeps the request
and the answer after the application exits. `ObserveContext` waits for an
answer from either place. The application keeps its `RequestRef` unchanged
across restarts and acknowledges the answer once it has acted on it.

```go
package main

import (
	"context"
	"log"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go/client"
	facade "github.com/openabstractions/abstraction-facade/go"
)

func main() {
	ctx := context.Background()
	binding, err := facade.Discover().ResolveService(ctx, facade.AsksApplicationV2Contract, facade.Requirements{})
	if err != nil {
		log.Fatal(err)
	}
	// A 30-second observation needs a call budget above the 5-second default.
	transport := binding.Transport()
	transport.Timeout = 35 * time.Second
	choices := asks.NewChoiceWithTransport(transport)
	now := time.Now()
	ref := asks.RequestRef{Key: "export-format-42", ReplayUntilMs: now.Add(24 * time.Hour).UnixMilli()}
	obs, err := choices.AskContext(ctx, asks.ChoiceRequest{
		RequestRef:     ref,
		Title:          "Export the drawing as",
		Options:        []asks.ChoiceOption{{ID: "png", Label: "PNG image"}, {ID: "svg", Label: "SVG drawing"}},
		PendingUntilMs: now.Add(time.Hour).UnixMilli(),
	})
	for err == nil && obs.Outcome == asks.ChoiceOutcomePending {
		obs, err = choices.ObserveContext(ctx, ref, 30000)
	}
	if err != nil {
		log.Fatal(err)
	}
	if obs.Outcome != asks.ChoiceOutcomeAnswered {
		log.Println("no choice:", obs.Outcome)
		return
	}
	log.Println("export as", obs.Answer.Option)
	if _, err := choices.AcknowledgeContext(ctx, ref, *obs.Answer); err != nil {
		log.Fatal(err)
	}
}
```

`ShareContext` admits the same choice and lets an assistant the person
enrolled pick among the options it names (ASK-A12). A choice grants no right.

### Post a notification

`ResolveAsksNotification` binds `notification@1`. `PostContext` shows the
title, an optional body and up to two actions in the session's native
notification, and the service records the person's action after the poster
exits. `ObserveContext` reads that action. A program the person blocked reads
`suppressed`, and the rate and live limits read `exhausted`; neither stores
anything.

```go
package main

import (
	"context"
	"log"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go/client"
	facade "github.com/openabstractions/abstraction-facade/go"
)

func main() {
	ctx := context.Background()
	notifications, err := facade.Discover().ResolveAsksNotification(ctx, facade.Requirements{})
	if err != nil {
		log.Fatal(err)
	}
	now := time.Now()
	ref := asks.RequestRef{Key: "render-done-42", ReplayUntilMs: now.Add(24 * time.Hour).UnixMilli()}
	obs, err := notifications.PostContext(ctx, asks.NotificationRequest{
		RequestRef: ref,
		Title:      "Render finished",
		Body:       "drawing-42.png is ready.",
		Actions:    []asks.NotificationAction{{ID: "open", Title: "Open", Activation: asks.NotificationActivationApp}},
		ExpiresMs:  now.Add(time.Hour).UnixMilli(),
		Delivery:   asks.NotificationDeliveryNow,
	})
	if err != nil {
		log.Fatal(err)
	}
	log.Println("notification", obs.Outcome)
}
```

### Catalogue questions

`ResolveAsksApplication` binds the earlier `application@1` profile. `AskContext` names a
question from the [fixed catalogue](#catalogue) and fills its slots; this layer words
it. `Ask` and `Observe` decide `abstraction.asks/question.ask` on `account`,
which the `ask` default permits. New applications use the three profiles
above.

## Catalogue

The closed list a legacy `application@1` caller chooses from, generated from
[`go/questions.go`](go/questions.go). `go -C go test ./... -count=1` fails
when this table and that file disagree; run it with `-update` to regenerate
the table in place. A new question is one appended `Question` in that file.

<!-- questions-table:start -->
| id | wording shown to the person | what answering allows |
|---|---|---|
| `registry.program.review` | `Review updated programs (native presentation from retained image facts).` | `keep`: the app stays registered, confirmed · `not_now`: refused now, asked again next time · `repair`: refused now, asked again next time |
| `setup.models` | `Set up models (native presentation from retained Setup facts).` | `setup`: permitted now, asked again next time · `not_now`: refused now, asked again next time |
| `application.agent_update` | `Update the {members}{membersmore}{memberslast} connections? Keep these updated connections as your assistants. Each access permission is reviewed separately. Restart {members}{membersmore}{memberslast} to finish. Request {code}.` | `update`: permits only this prepared set · `not_now`: preserves the connections; remembered for this prepared set |
| `application.command.once` | `{operation}{operationmore}? {program} requests this once. Command {command}. Request {code} expires {until}.` | `once`: permitted now, asked again next time · `refuse`: refused now, asked again next time |
| `application.agent_enrollment` | `Connect {title}?` | `keep`: the app stays registered, confirmed · `refuse`: refused now, asked again next time |
| `runtime.machine.run_models` | `Run models on {machine} too?` | `allow`: permitted now, asked again next time · `refuse`: refused now, asked again next time |
| `runtime.machine.pair` | `Pair these computers? Check that both computers show {check}. This computer allows: {given} {givenmore} The other computer allows: {received} {receivedmore} Permissions stay until removed in the Panel. {givenreplacement} {receivedreplacement} Each computer approves separately. Details: Verified peer key {peer}. Local binding {binding}. This computer's source: {givensource}. The other computer's source: {receivedsource}. Request {code} expires {until}.` | `once`: pairs the computers; the listed permissions last until removed in the Panel · `refuse`: nothing is paired |
| `content.replace` | `{asker} requests a one-time replacement of {target} with {replacement}. Request {code} expires {until}.` | `once`: permitted now, asked again next time · `never`: refused permanently, remembered |
| `rights.register` | `{asker} wants to: {rights}` | `allow`: permitted now, asked again next time · `refuse`: refused now, asked again next time · `never`: refused permanently, remembered |
| `box.folder.change` | `{asker} asks to let {box} change files in {folder}` | `allow`: the box may change files in the folder until the person removes it · `refuse`: the box does not get the folder; asked again next time |
| `download.reach` | `{asker} wants to fetch from {host}` | `allow`: permitted permanently, remembered · `once`: permitted now, asked again next time · `refuse`: refused now, asked again next time · `never`: refused permanently, remembered |
| `rights.first_use` | `{program} wants to {action} on {resource}` | `allow`: adds a lasting permission for this program, action and resource · `refuse`: refused now, no rule written, asked again next time · `never`: adds a lasting deny for this program, action and resource |
| `application.self_registered` | `Let {title} use OpenAbstractions? {title} will be able to: {requests}. In {title}'s words: {purposes}. You can turn it off on the Apps page in OpenAbstractions.` | `keep`: the app stays registered, confirmed · `not_now`: refused now, asked again next time |
| `application.self_registered_no_requests` | `Let {title} use OpenAbstractions? You can turn it off on the Apps page in OpenAbstractions.` | `keep`: the app stays registered, confirmed · `not_now`: refused now, asked again next time |
| `rights.change` | `Let {requester} {change}? Program {program}. Action {action}. Resource {resource}. Request {code} expires {until}.` | `allow`: applies the requested rights change, which lasts until removed · `not_now`: nothing changes |
| `engine.install` | `Install the {engine} engine from {publisher}? Request {code} expires {until}.` | `install`: the runtime declares the Catalog's engine package; no rule is written · `not_now`: nothing is declared |
| `messages.full_tools` | `Let {sender}'s messages (chat '{senderchat}') use all of {receiver}'s tools in this conversation (chat '{receiverchat}')? Request {code} expires {until}.` | `allow`: this sender's messages may use all of the agent's tools in this conversation for 24 hours; no rule is written · `not_now`: nothing changes; the turn stays reply-only |
| `system.securitylog.read` | `{asker} wants to read one page of the Windows Security log. Windows asks for administrator approval next. Request {code} expires {until}.` | `once`: permitted now, asked again next time · `refuse`: refused now, asked again next time · `never`: refused permanently, remembered |
<!-- questions-table:end -->

`rights.first_use` is the installed runtime's first-use prompt, and
`rights.register` serves the legacy registration flow. Entries without a
current caller stay so that retained records still decode and replay.

## Words

| word | meaning |
|---|---|
| **question** | one name from the closed list in [`go/questions.go`](go/questions.go), with the slots it declares |
| **[ask](https://openabstractions.github.io/reference.html#concept-asks.question-ask)** | an application filling a question's slots; pending until a person answers, and one record however many times it is asked |
| **answer** | a record the person keeps: the text as the person saw it, who asked, what the platform proved about who connected, and when |
| **kept** | an answer that stops the question being asked again; `once` is not kept, `never` always is |
| **via** / **for** | the program that connected, bound by this service; and the program it asks on behalf of, on its word (deprecated, kept for explicitly selected native integration; CONTRACT.md ASK-A5) |

[CONTRACT.md](CONTRACT.md) holds admission, waiting, replay, authorization,
bounds and the operator rules. Its rule ids, `ASK-A1` and the rest, are what
tests and refusals cite.

Service refusals carry an optional stable `code` beside the diagnostic `error`
text, and either nonempty field means refusal. Go clients return
`*RemoteError` with the code and message, and known native sentinels match
with `errors.Is`. The [code constants](go/errors.go) define the vocabulary; an
unclassified failure uses `internal`. Diagnostic wording is not an API.

### Operator answering and history

The generated [`QuestionOperator`](https://openabstractions.github.io/reference.html#concept-asks.question-operator) service provides bounded latest-book history
and explicit catalog-option answering. A host enables it with a typed peer
authorization callback before serving. The callback can use the rights service;
ordinary same-account applications remain unauthorized by default.

Go applications use the [client.Operator](https://openabstractions.github.io/reference.html#concept-asks.question-operator-client) wrapper that `ResolveAsksOperator` returns, with
`ListQuestionsContext` / `AnswerQuestionContext`. A history
gap requires restarting enumeration from an empty cursor. After an uncertain
answer reply, explicitly retry the same ID and option to recover the original
decision. Recorded answers do not grant resource authority.

`RetireQuestionContext(ctx, id)` dismisses a retained pending or answered
question (ASK-O4). It returns `retired` with the question's last metadata,
`unknown`, `invalid`, `forbidden` or `unavailable`. Repeat the same ID to
reconcile an uncertain reply. An application's later Ask or Observe for that
key reports `gone`, and the key never admits a new question. Python operators
use `Machine.resolve_asks_operator()`.

The [permission journey](https://github.com/openabstractions/abstractions/blob/main/examples/rights-playground/README.md)
shows Identity, Rights and Asks carrying native consent through to an applied
rule and a credential-bearing operation.

## Obtain

- **Go.** `go get github.com/openabstractions/abstraction-asks/go`. Current
  release [`go/v0.5.0`](https://github.com/openabstractions/abstraction-asks/releases/tag/go%2Fv0.5.0).
  Standard library plus
  [abstraction-identity](https://github.com/openabstractions/abstraction-identity)
  (which brings `golang.org/x/sys`).
- **C++.** [The `abstraction::asks_client` package](cpp/README.md).
- **Other languages.** Generated protocol and client packages in this
  repository, resolved through the facade.

The standalone `asksd` service, the `asks` command and `openabstractions
serve asks` are removed (docs/REMOVED.md entry 26); `openabstractions
questions` answers through the runtime.

## Where it sits

Below: [abstraction-identity](https://github.com/openabstractions/abstraction-identity)
(who connected) and [abstraction-cas](https://github.com/openabstractions/abstraction-cas)
(the question book's files). Above:
[abstraction-rights](https://github.com/openabstractions/abstraction-rights)
raises first-use and registration questions through it.

One layer of [openabstractions](https://github.com/openabstractions/abstractions).
Every layer names one thing local tools rebuild on their own; the name means the
same in each language that implements it, and the conformance scenarios are what
hold an implementation to it.

## Requirements

Go 1.26 or newer. On Windows and macOS a native popup shows each question.
The macOS popup's person-present check over a full-screen app is not built.
Linux has no presenter: a Linux person answers questions on the Panel's
Questions page.

## Status

**In development.** The Go module is published as `go/v0.8.0`. No conformance
scenario cites this layer, and the API carries no stability promise.

## Licence

Apache-2.0. See [LICENSE](https://github.com/openabstractions/abstraction-asks/blob/main/LICENSE).

<!-- BEGIN GENERATED PERMISSION DEFINITIONS -->

## Permission definitions

Generated from the existing compiled catalogue. [RIGHTS.json](RIGHTS.json) contains the complete action/profile records, disclosure, lifecycle, first-use behavior, selector support and finite bundles.

This reference records compiled receiving support; RIGHTS.json names the compilation context. A connected runtime advertises current availability and selector support. These definitions supply no grant.

| Action | Resource profile | Owning operations | First-use targets | Compiled receiver |
|---|---|---|---|---|
| `abstraction.asks/notification.post` | `abstraction.rights/legacy-exact-string@1` | `abstraction.asks/notification@1#Post`, `abstraction.asks/notification-operator@1#Act` | `none` | served in compiled context |
| `abstraction.asks/question.answer` | `abstraction.rights/legacy-exact-string@1` | `abstraction.asks/responder@1#ListAnswerable`, `abstraction.asks/responder@1#Answer`, `abstraction.asks/responder@1#ListChoices`, `abstraction.asks/responder@1#AnswerChoice`, `abstraction.asks/responder@1#RequestAnswering` | Legacy `exact` | served in compiled context |
| `abstraction.asks/question.ask` | `abstraction.rights/legacy-exact-string@1` | `abstraction.asks/application@1#Ask`, `abstraction.asks/application@2#Ask`, `abstraction.asks/application@2#ShareChoice` | `none` | served in compiled context |

<!-- END GENERATED PERMISSION DEFINITIONS -->
