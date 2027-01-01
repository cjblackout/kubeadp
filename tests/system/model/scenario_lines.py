"""Scenarios of real use that no program can read from the code.

Each group has an area, the dimensions it is repeated for, and its lines. One
line is one statement about the product that a case proves on a test cluster
by the effect, not by a status code. scenarios() yields one id per line and
combination: "<area>: <line> [engine=opencode run=job]".

A line is removed only when the product loses the behaviour.
"""
from __future__ import annotations

from itertools import product

ENGINE = ("engine", ("opencode", "claude-code", "antigravity"))
RUN = ("run", ("job", "session"))
HOST = ("hosts", ("jobs", "sessions", "both"))
ROLE = ("role", ("nobody", "viewer", "operator", "admin"))
SIGNIN = ("sign-in", ("token", "oidc"))
DEVICE = ("device", ("desktop", "phone"))
THEME = ("theme", ("light", "dark"))
KIND = ("kind", ("Agent", "AgentTemplate", "Job", "CronJob", "AgentSession",
                 "Project", "Team", "A2APolicy", "Role", "KubeadpConfig"))
PART = ("part", ("controller", "server", "agent pod", "repo-sync"))
SERVICE = ("service", ("model", "memory", "git host", "API server",
                       "identity provider", "message server"))
FAULT = ("fault", ("slow", "refuses", "ends in the middle", "wrong answer",
                   "returns after 5 minutes"))
RUNTIME = ("runtime", ("runc", "gvisor", "kata"))

GROUPS: list[tuple[str, tuple, tuple[str, ...]]] = [
    ("life of a run", (ENGINE, RUN), (
        "starts, answers and shows the answer in console, command line and REST alike",
        "keeps its conversation over a restart of the agent pod",
        "keeps its files over a restart of the agent pod",
        "keeps its conversation over an update of the agent image",
        "stops on request and leaves no process behind",
        "can be stopped while it starts",
        "can be stopped twice without an error",
        "takes a message while the model answers",
        "takes a message while a tool runs",
        "takes three messages in a row, in their order, each once",
        "takes a message of 100 KB and one with umlauts, quotes and line breaks",
        "continues after the context limit by compaction and still knows an early fact",
        "reports the reason when the model refuses the key",
        "reports the reason when the model is unknown",
        "reports the reason when the quota is used up",
        "uses exactly the model that its spec names",
        "uses the effort that its spec names",
        "sees the instructions of agent, project and run in the documented order",
        "sees a changed instruction as documented",
        "calls a tool of an MCP server and uses its answer",
        "loads a skill and uses it",
        "saves a fact to the memory and another run of the project finds it",
        "writes no secret into log, event, status or export",
        "disappears after deletion with folder, branch, account, Secrets and memory rows of its own",
        "with the same name after a deletion starts empty",
    )),
    ("job", (ENGINE,), (
        "changes files, commits and gives the diff that git shows",
        "forks from a finished job with its files and leaves the first one unchanged",
        "forks from a running job",
        "starts from the worktree of another job",
        "starts from a patch, from a branch, from a tag and from a commit",
        "is retried with a prompt and remembers the first attempt",
        "is retried after a failed compaction and keeps its earlier result when refused",
        "is retried automatically after a loss of the connection",
        "ends with the reason at its time limit and keeps its files",
        "is recognised as stalled and handled by the policy",
        "waits when the agent is full and starts in order",
        "is paused, resumed and ends with the right answer",
        "is reviewed by a second job that sees the diff and cannot change it",
        "exports a patch that git am applies to a fresh clone",
        "discards and reverts changes file by file",
        "answers every action in its last second without a server error",
        "works in a repository without a first commit",
        "works in a repository with submodules, large files and a long history",
        "does not see the worktree of another job",
        "without a repository works in an empty folder",
    )),
    ("session", (ENGINE,), (
        "is opened in the terminal of the console, takes keys, sizes and paste",
        "shows two viewers the same terminal",
        "is shared by a link read-only, and by a link that may write",
        "loses its viewers at once when the link is withdrawn or runs out",
        "takes a changed model, name, instruction and grant as documented",
        "restarts alone; the other sessions of the agent go on",
        "is suspended and resumed with its conversation",
        "starts subagents and shows them",
        "opens a second repository only with a grant",
        "reports remote control as on, off, waiting and not supported",
        "accepts the terms of the engine as its spec says",
        "uses a renewed sign-in without a restart",
        "reports an expired sign-in and names the way to renew it",
        "falls back to backoff when the engine ends at once, and recovers",
    )),
    ("schedule", (ENGINE,), (
        "creates its job on time in the time zone of the spec",
        "follows each concurrency policy when the job before still runs",
        "handles a missed start inside and outside the starting deadline",
        "is triggered by hand and by its next time without a double start",
        "suspended creates nothing and continues at the next time",
        "keeps its jobs when it is deleted or as the policy says",
        "crosses the change to and from summer time without a lost or double job",
    )),
    ("agent", (ENGINE, HOST), (
        "becomes ready from nothing with the least possible spec",
        "takes every setting of its template and prefers its own",
        "follows a changed template",
        "goes to standby when idle and wakes for a new run without losing it",
        "is suspended and resumed with its runs",
        "is updated without losing a run that waits",
        "gets a larger volume",
        "without persistence starts empty and says so",
        "with a wrong image, a missing Secret, a missing ConfigMap and a full volume names the cause",
        "is deleted while runs are active, and leaves nothing or what the policy keeps",
        "signs in by the page of the console, by a key and by a mounted Secret",
        "signs out and its runs report it",
        "gets a new project and a removed project without losing other runs",
        "runs with node selector, tolerations, limits, extra volumes and sidecars",
        "hosts the kinds its spec names and refuses the kind it does not",
    )),
    ("isolation", (ENGINE, RUNTIME), (
        "a job cannot read files of another job",
        "a job cannot read the token of the agent",
        "a job cannot read credentials that it did not get",
        "a job cannot read the process list and memory of another run",
        "a job reaches only the hosts that are allowed",
        "a job cannot write outside its worktree and grants",
        "a job cannot get more rights by an environment variable or a link in the repository",
        "a read-only grant refuses to write and a writable one allows it",
        "sandbox off is refused where the rule forbids it",
        "a fork, a review and an export work inside the sandbox",
    )),
    ("rights", (ROLE, SIGNIN), (
        "sees exactly the objects of its namespaces",
        "gets the documented refusal for every action beyond its role",
        "sees no button in the console for what it may not do",
        "loses access at once when its binding is removed",
        "keeps working when its token is renewed in the middle of an action",
        "has its name in the audit record of every change",
        "cannot read a Secret by any page or route",
        "cannot use the token of another audience, an expired or a changed one",
    )),
    ("messages between agents", (ENGINE, ("from", ("job", "session")), ("to", ("job", "session"))), (
        "a message arrives once with the true sender",
        "a question is answered and the answer finds the sender",
        "a message to a run that is gone, ended, killed or not yet started ends with an answer",
        "a message is refused when the policy forbids it",
        "the limit of messages and hops stops a loop",
        "a message waits over a restart of the receiver and expires at its time",
        "an interrupting message stops the turn, others wait for its end",
    )),
    ("object", (KIND, ("way", ("console", "kubectl", "rest"))), (
        "is created with the least and with all fields, and reads back equal",
        "is changed, and the change is in the cluster",
        "changed by two at once refuses the second with a clear text",
        "with a wrong value names the field",
        "is deleted, asks before in the console, and names what depends on it",
        "with a name at the longest length, and one longer, behaves as documented",
        "is listed, sorted, filtered and paged with 500 objects",
    )),
    ("fault of a part", (PART, ("moment", ("idle", "a run starts", "a run works", "a run ends", "an object is deleted"))), (
        "after a kill no run is lost, doubled or stuck",
        "after a kill every object reaches its right state again",
        "after a kill for memory the cause is reported",
        "two copies during an update do not work against each other",
    )),
    ("fault of a service", (SERVICE, FAULT), (
        "runs that need it wait or fail with its name, others go on",
        "the state is right again without a hand after it returns",
        "the log names the fault once and its end, not every attempt",
    )),
    ("fault of the cluster", (), (
        "a node is drained while jobs and sessions run",
        "a node disappears without a goodbye",
        "the volume of the workspace is full, and is freed again",
        "the volume of the database is full",
        "the clock of a node is 10 minutes wrong",
        "the quota of the namespace refuses the pod of an agent",
        "an image cannot be pulled and then can",
        "a Secret, a ConfigMap and a ServiceAccount are deleted by hand and return or are reported",
        "a finalizer does not block the deletion of a namespace",
        "a network policy cuts agent and controller, and is removed",
        "the certificate of the webhook runs out and is renewed",
        "the leader of two controllers changes during a start",
        "the database of an agent is damaged and the agent says so",
        "the operator is uninstalled and installed again; the objects and data are used again",
    )),
    ("repository", (("host", ("github", "gitlab", "gitea", "other")), ("access", ("public", "token", "ssh key"))), (
        "is cloned, followed and used by a job",
        "with a wrong credential names repository and cause",
        "that is renamed, emptied or force-pushed is followed or reported",
        "gets a pushed branch only when the credential of the run allows it",
        "over a proxy and with an own certificate authority works",
    )),
    ("load", (), (
        "a day with 500 jobs, 20 sessions and 50 schedules loses nothing",
        "50 jobs created in one second all end, in order per agent",
        "20 agents start at once",
        "a log of 1 GB opens and scrolls in the console",
        "a diff of 10,000 files is shown or refused with a text",
        "a list of 5,000 jobs answers in under a second",
        "30 viewers follow one session",
        "the memory of controller, server and agent is flat over 8 hours",
        "the number of threads, files and database rows is flat over 8 hours",
        "the disk is flat over 200 jobs with clean-up on",
        "one busy agent does not slow the others",
        "requests over the limit are refused and the next minute works again",
        "all of it again while faults of the parts happen in between",
    )),
    # One day, not minutes: what only shows when an installation is used for long.
    ("long run", (ENGINE,), (
        "an agent works a day without a restart and its memory returns to the first level after every quiet time",
        "a thousand jobs one after another on one agent leave no process, folder, database row or open file behind",
        "a job that runs all day keeps its conversation, log and files",
        "a session with a message every quarter of an hour answers as fast at the end of the day as at its start",
        "a conversation that was compacted 20 times still knows its first task",
        "tokens, certificates and sign-ins are renewed again and again without a failed request",
        "a schedule of every five minutes misses no run in a day and starts none twice",
        "a viewer that stays connected all day gets every line once",
        "a repository that changes every five minutes stays in sync and its store stays small",
        "logs, history and database stay within their limits and the oldest entries go first",
        "pods that are replaced every hour lose no run",
    )),
    ("upgrade", (("from", ("2026.12.1", "2026.12.2", "2026.12.3", "2026.12.4")),), (
        "with running jobs loses none",
        "with running sessions keeps their conversations",
        "keeps every object valid and every setting in effect",
        "keeps logs, files, worktrees, sign-ins and memory",
        "updates the schemas and the database once and only once",
        "that stops in the middle is continued",
        "back to the version before works or is refused with a text",
        "with the old command line against the new server works or names the version",
        "with agents of the old image under the new controller works",
    )),
    ("user story", (ENGINE,), (
        "install, sign in, connect a repository, run a job, review it and push its branch, all in the console",
        "two teams work at the same time on one installation and neither sees or slows the other",
        "a new version of the engine continues the conversations of the old one",
    )),
    ("platform", (("kubernetes", ("oldest supported", "newest")),), (
        "the product installs, runs a job and a session, and is removed",
        "a backup of the objects and volumes restores on an empty cluster and the conversations continue",
    )),
    ("installation", (("way", ("helm", "argo cd", "manifests")),), (
        "with the default values gives a console that opens and a job that ends",
        "with every group of values switched off and on works",
        "with a wrong value is refused before anything is changed",
        "twice in one cluster in two namespaces does not collide",
        "with only the rights of the documentation is possible",
        "is removed without a rest except what the documentation names",
        "of the published chart and images equals the one of the repository",
        "works on arm64 and amd64",
    )),
    ("page of the console", (DEVICE, THEME), (
        "no page has text that is cut, overlaps or leaves its box",
        "no page scrolls sideways",
        "every page says that it loads, is empty, is refused or failed, each in its own words",
        "every table sorts, filters, clears and pages, and keeps it on return",
        "every form opens with the present values and sends only changes",
        "every form shows the error of the server at the field",
        "every deletion asks, names the object and can be cancelled",
        "every address opens directly, after a reload and with the back key",
        "every page can be used with the keyboard alone",
        "every page has names for a screen reader",
        "every page follows a change made by kubectl without a reload",
        "a lost connection is shown and ends by itself",
        "a session that ends returns to the sign-in and then to the page",
        "times are shown in the zone of the viewer and in full words",
    )),
    ("command line", (("where", ("workstation", "pod", "inside a job")),), (
        "every command explains itself and refuses unknown arguments with code 2",
        "every command gives valid JSON with --json and the same content as text",
        "follow and wait end when the run ends, and survive a broken connection",
        "reads server, token and context from file, variable and argument in this order",
        "names the reason when the server, the right or the object is missing",
        "used by two at once does not damage its files",
        "completes in bash, zsh and fish",
    )),
    ("clean-up", (RUN,), (
        "removes only what is older than the rule says",
        "never touches a run that is active, kept or adopted",
        "removes worktree, branch, log, database rows and account together",
        "reports what it removed and what it could not remove",
        "works after months of objects at the first start",
    )),
    ("observation", (), (
        "every metric has the value that the objects show",
        "every event is sent once with the object it is about",
        "every record of the audit names who, what, when and the result",
        "no log line has a secret, a token or the text of a prompt",
        "one failure is one line with cause and advice",
        "the health answers are false when the part cannot work",
        "a support bundle has all that is needed and no secret",
        "the documented queries and alerts work with the metrics",
    )),
    ("real model", (ENGINE, RUN), (
        "signs in, answers, uses a tool, changes a file and commits",
        "compacts and continues",
        "takes a message in the middle of a turn",
        "reports its usage and quota",
        "resumes after a restart of the pod",
    )),
    ("documentation", (), (
        "every example of the documentation applies and works",
        "every command of the documentation runs as written",
        "every recipe is followed from its first to its last step",
        "every reason, label, metric and value named there exists, and every existing one is named",
    )),
]


def scenarios() -> list[str]:
    out = []
    for area, dims, lines in GROUPS:
        for line in lines:
            for combo in product(*[d[1] for d in dims]):
                tail = " ".join("%s=%s" % (d[0], v) for d, v in zip(dims, combo))
                out.append("%s: %s%s" % (area, line, " [%s]" % tail if tail else ""))
    return out
