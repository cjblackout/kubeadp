//! Server-only CLI surface for `kubeadp-cli`.
//!
//! Every command talks exclusively to the kubeadp server REST API using object
//! names and the caller's own credentials. Inside an agent, session, or job pod,
//! `KUBEADP_SERVER`, `KUBEADP_SERVER_CA_FILE`, and `KUBEADP_TOKEN_FILE` are
//! picked up automatically.

use std::io::{Read, Write};
use std::path::Path;
use std::thread;
use std::time::{Duration, Instant};

use clap::{Args, Parser, Subcommand};
use serde_json::{json, Value};

use crate::cli::cluster::{
    confirm_deletion, is_retryable_error, parse_duration_secs, render_item_value,
    render_list_value, urlencode, ClusterClient, OutputFormat, ResourceKind,
};
use crate::cli::config::{AuthMethod, CliConfig, ContextEntry};
use crate::cli::{auth, config};
use crate::core::args::{
    CatArgs, CleanArgs, CommitArgs, DiffArgs, DiscardArgs, ExportArgs, FilesArgs, ForkArgs, GcArgs,
    InitArgs, JobIdArg, ListArgs, MessageArgs, PauseArgs, RepairArgs, ResultArgs, RetryArgs,
    RevertArgs, ReviewArgs, StartArgs, WaitArgs,
};
use crate::core::runner::resolve_prompt;

/// Non-default exit code returned by `job wait`, `job watch`, and
/// `job logs --follow` (0 = Completed, 2 = terminal non-Completed, 3 = timeout).
#[derive(Debug)]
pub struct CliExit(pub i32);

impl std::fmt::Display for CliExit {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "exited with code {}", self.0)
    }
}

impl std::error::Error for CliExit {}

/// The build version reported by `kubeadp-cli --version`: baked in from
/// `KUBEADP_VERSION` at build time, `dev` otherwise.
const fn cli_version() -> &'static str {
    crate::build_version()
}

/// kubeadp-cli: unified CLI client for the kubeadp server
#[derive(Debug, Parser)]
#[command(
    name = "kubeadp-cli",
    author,
    version = cli_version(),
    about = "CLI client for the kubeadp server REST API",
    long_about = None
)]
pub struct KubeadpCli {
    #[command(flatten)]
    pub global_opts: GlobalOpts,

    /// kubeadp server base URL
    #[arg(
        global = true,
        long,
        env = crate::core::access_token::SERVER_ENV
    )]
    pub server: Option<String>,

    /// Bearer token for kubeadp server authentication
    #[arg(global = true, long, env = "KUBEADP_TOKEN")]
    pub token: Option<String>,

    /// Target Kubernetes namespace (overrides active context)
    #[arg(
        global = true,
        short = 'n',
        long,
        env = crate::core::access_token::NAMESPACE_ENV
    )]
    pub namespace: Option<String>,

    /// Target Agent name when creating jobs or sessions
    #[arg(global = true, long)]
    pub agent: Option<String>,

    #[command(subcommand)]
    pub command: TopCommand,
}

#[derive(Debug, Args, Clone, Default)]
pub struct GlobalOpts {
    /// Print JSON output instead of human-readable text
    #[arg(global = true, long)]
    pub json: bool,

    /// Skip interactive confirmation prompts on destructive commands
    #[arg(global = true, long, short = 'y')]
    pub yes: bool,
}

#[derive(Debug, Subcommand)]
pub enum TopCommand {
    /// Get cluster resources (agents, jobs, templates, sessions, projects, teams, cronjobs)
    Get(GetArgs),
    /// Describe a cluster resource
    Describe(DescribeArgs),
    /// List cluster resources
    List(ListResourceArgs),
    /// Manage CLI configuration and contexts
    Config {
        #[command(subcommand)]
        command: ConfigCommand,
    },
    /// Authenticate with the kubeadp server
    Auth {
        #[command(subcommand)]
        command: AuthSubcommand,
    },
    /// Agent operations (including info, models, projects, quota, gc, repair, init, auth)
    Agent {
        #[command(subcommand)]
        command: AgentCommand,
    },
    /// CronJob operations
    Cronjob {
        #[command(subcommand)]
        command: CronjobCommand,
    },
    /// AgentSession operations
    Session {
        #[command(subcommand)]
        command: SessionCommand,
    },
    /// Team inspection operations
    Team {
        #[command(subcommand)]
        command: TeamCommand,
    },
    /// AgentTemplate operations
    Template {
        #[command(subcommand)]
        command: TemplateCommand,
    },
    /// A2A mesh operations (directory, policies, audit)
    A2a {
        #[command(subcommand)]
        command: A2aCommand,
    },
    /// Job lifecycle and inspection commands (by Job object name)
    Job {
        #[command(subcommand)]
        command: Box<JobCommand>,
    },
    /// Print shell completion scripts
    Completion,
    /// Print the kubeadp-cli version
    Version,
}

#[derive(Debug, Args)]
pub struct GetArgs {
    /// Resource type (agents, jobs, templates, sessions, projects, teams, cronjobs)
    pub resource: String,
    /// Optional resource name
    pub name: Option<String>,
    /// Output format
    #[arg(short = 'o', long = "output", value_enum, default_value_t = OutputFormat::Table)]
    pub output: OutputFormat,
    /// List across all namespaces
    #[arg(short = 'A', long = "all-namespaces")]
    pub all_namespaces: bool,
    /// Watch for changes (polling)
    #[arg(short = 'w', long = "watch")]
    pub watch: bool,
}

#[derive(Debug, Args)]
pub struct DescribeArgs {
    /// Resource type (agents, jobs, templates, sessions, projects, teams, cronjobs)
    pub resource: String,
    /// Resource name
    pub name: String,
    /// Output format
    #[arg(short = 'o', long = "output", value_enum, default_value_t = OutputFormat::Yaml)]
    pub output: OutputFormat,
}

/// `template describe <name>`: the kind is the command group.
#[derive(Debug, Args)]
pub struct DescribeNamedArgs {
    /// Resource name
    pub name: String,
    /// Output format
    #[arg(short = 'o', long = "output", value_enum, default_value_t = OutputFormat::Yaml)]
    pub output: OutputFormat,
}

#[derive(Debug, Args)]
pub struct ListResourceArgs {
    /// Resource type (agents, jobs, templates, sessions, projects, teams, cronjobs)
    pub resource: String,
    /// Output format
    #[arg(short = 'o', long = "output", value_enum, default_value_t = OutputFormat::Table)]
    pub output: OutputFormat,
    /// List across all namespaces
    #[arg(short = 'A', long = "all-namespaces")]
    pub all_namespaces: bool,
}

#[derive(Debug, Subcommand)]
pub enum ConfigCommand {
    /// Manage named contexts
    Context {
        #[command(subcommand)]
        command: ContextCommand,
    },
    /// Print the current configuration
    View,
}

#[derive(Debug, Subcommand)]
pub enum ContextCommand {
    /// List configured contexts
    List,
    /// Switch the active context
    Use { name: String },
    /// Add or update a context
    Add {
        name: String,
        #[arg(long)]
        server: String,
        #[arg(long, default_value = "default")]
        namespace: String,
        #[arg(long, default_value = "token")]
        auth_method: String,
        #[arg(long)]
        ca_bundle: Option<String>,
        #[arg(long)]
        use_now: bool,
    },
    /// Delete a context
    Delete { name: String },
}

#[derive(Debug, Subcommand)]
pub enum AgentCommand {
    /// Suspend an agent
    Suspend { name: String },
    /// Resume a suspended agent
    Resume { name: String },
    /// Show an agent's quota
    Quota { name: String },
    /// Refresh an agent's quota
    QuotaRefresh { name: String },
    /// Show an agent's worker info and capabilities
    Info { name: String },
    /// List the models an agent can use
    Models { name: String },
    /// List the projects configured on an agent
    Projects { name: String },
    /// Garbage collect stale terminal jobs on an agent
    Gc {
        name: String,
        #[command(flatten)]
        args: GcArgs,
    },
    /// Run worker runtime initialization on an agent
    Init {
        name: String,
        #[command(flatten)]
        args: InitArgs,
    },
    /// Repair all orphaned git worktrees on an agent
    Repair {
        name: String,
        #[command(flatten)]
        args: RepairArgs,
    },
    /// Manage an agent's engine authentication
    Auth {
        name: String,
        /// Optional action: status (default), methods, start, code, cancel
        #[arg(default_value = "status")]
        action: String,
        /// Auth code (for action=code)
        #[arg(long)]
        code: Option<String>,
    },
    /// Cancel an in-progress engine authentication flow on an agent
    AuthCancel { name: String },
    /// Open a shell on an agent (Ctrl-] detaches)
    Attach { name: String },
}

#[derive(Debug, Subcommand)]
pub enum CronjobCommand {
    /// Trigger a cronjob immediately
    Trigger { name: String },
    /// Suspend a cronjob
    Suspend { name: String },
    /// Resume a cronjob
    Resume { name: String },
}

#[derive(Debug, Subcommand)]
pub enum SessionCommand {
    /// List sessions in the namespace
    Ls,
    /// Get a session by name
    Get { name: String },
    /// Apply/create a session on an agent
    Apply(SessionApplyArgs),
    /// Delete a session
    Delete { name: String },
    /// Start a session
    Start { name: String },
    /// Stop a session
    Stop { name: String },
    /// Restart a session
    Restart { name: String },
    /// Print session logs
    Logs { name: String },
    /// List the files in the folder of a session
    Files {
        name: String,
        /// Path inside the folder
        path: Option<String>,
        /// Levels to list (1 to 4, default 1)
        #[arg(long)]
        depth: Option<u32>,
    },
    /// Print a file of the folder of a session
    Cat {
        name: String,
        /// Path inside the folder
        path: String,
        /// Lines to print, for example 10:40
        #[arg(long)]
        lines: Option<String>,
        /// Maximum number of bytes to read
        #[arg(long)]
        max_bytes: Option<u64>,
    },
    /// Send a message to a session
    Message { name: String, message: String },
    /// Attach to a session's terminal, read-only by default (Ctrl-] detaches)
    Attach {
        name: String,
        /// Type into the session; requires update on agentsessions/terminal
        #[arg(long)]
        write: bool,
    },
    /// Enable or update a share link for a session (read-only by default)
    Share {
        /// Session object name
        name: String,
        /// Expiry duration (e.g. 1h, 24h); omit to keep existing expiry, "0" to remove it
        #[arg(long)]
        expires_in: Option<String>,
        /// Allowed IP address or CIDR range (repeatable); omit to keep the existing list
        #[arg(long = "allowed-ip")]
        allowed_ips: Vec<String>,
        /// Allow everybody with the link to type into the session terminal
        #[arg(long)]
        allow_typing: bool,
        /// Output format (text or json)
        #[arg(short = 'o', long = "output", default_value = "text")]
        output: String,
    },
    /// Disable the share link for a session
    Unshare {
        /// Session object name
        name: String,
        /// Output format (text or json)
        #[arg(short = 'o', long = "output", default_value = "text")]
        output: String,
    },
}

/// Arguments to create a session on an agent that hosts sessions.
#[derive(Debug, Args)]
pub struct SessionApplyArgs {
    /// Object name of the session; optional when --display-name is given, the
    /// server derives it from the display name
    #[arg(required_unless_present = "display_name")]
    pub name: Option<String>,
    /// Human-readable display name shown in the console and CLI; when set (and
    /// no object name is given) the server derives the object name from it
    #[arg(long)]
    pub display_name: Option<String>,
    /// Project the session works in; must be attached to the agent
    #[arg(long)]
    pub project: String,
    /// Repository of the project; required when the project has several
    #[arg(long)]
    pub repository: Option<String>,
    /// Branch the session starts from (default: the branch of the repository in the project)
    #[arg(long)]
    pub base_branch: Option<String>,
    /// Model of the session (`agent models` lists the ones the agent knows)
    #[arg(long)]
    pub model: String,
}

#[derive(Debug, Subcommand)]
pub enum TeamCommand {
    /// List teams in the namespace
    Ls,
    /// Describe a team
    Describe { group: String },
}

#[derive(Debug, Subcommand)]
pub enum TemplateCommand {
    /// Get agent templates (list or by name)
    Get(GetArgs),
    /// Describe an agent template
    Describe(DescribeNamedArgs),
}

#[derive(Debug, Subcommand)]
pub enum AuthSubcommand {
    /// Verify credentials against the server and save a context
    Login {
        /// kubeadp server URL (e.g. https://kubeadp.example.org)
        server: String,
        /// Context name to save (defaults to the server host)
        #[arg(long)]
        name: Option<String>,
        /// Default namespace for this context
        #[arg(long, default_value = "default")]
        namespace: String,
        /// Optional path to a PEM CA bundle for TLS verification
        #[arg(long)]
        ca_bundle: Option<String>,
        /// Authentication method (token, kubeconfig, oidc, none)
        #[arg(long, default_value = "token")]
        auth_method: String,
        /// Read the bearer token from a file; the context keeps the path, not the token
        #[arg(long, conflicts_with = "token_stdin")]
        token_file: Option<std::path::PathBuf>,
        /// Read the bearer token from stdin (never stored in config.toml)
        #[arg(long, conflicts_with = "token_file")]
        token_stdin: bool,
    },
    /// Show resolved credential status
    Status,
    /// Show resolved credential source (token is redacted)
    Token,
    /// Show current principal and server auth mode
    Whoami,
    /// Clear the active context
    Logout,
}

#[derive(Debug, Args)]
pub struct JobStartCliArgs {
    #[command(flatten)]
    pub start: StartArgs,
    /// Repository of the project; required when the project has several
    #[arg(long)]
    pub repository: Option<String>,
    /// Wait for the job to reach a terminal state (exit 0: Completed, 2: other terminal, 3: timeout)
    #[arg(long)]
    pub wait: bool,
    /// Timeout used with --wait (e.g. 60s, 30m, 2h)
    #[arg(long)]
    pub timeout: Option<String>,
    /// Print the request body without creating the Job
    #[arg(long)]
    pub dry_run: bool,
    /// Output format
    #[arg(short = 'o', long = "output", value_enum, default_value_t = OutputFormat::Json)]
    pub output: OutputFormat,
}

#[derive(Debug, Args)]
pub struct JobListCliArgs {
    #[command(flatten)]
    pub list: ListArgs,
    /// Output format
    #[arg(short = 'o', long = "output", value_enum, default_value_t = OutputFormat::Table)]
    pub output: OutputFormat,
    /// List across all namespaces
    #[arg(short = 'A', long = "all-namespaces")]
    pub all_namespaces: bool,
}

#[derive(Debug, Args)]
pub struct JobGetCliArgs {
    /// Job object name
    pub name: String,
    /// Output format
    #[arg(short = 'o', long = "output", value_enum, default_value_t = OutputFormat::Table)]
    pub output: OutputFormat,
}

#[derive(Debug, Args)]
pub struct JobLogsCliArgs {
    /// Job object name
    pub name: String,
    /// Follow log output live (SSE stream); exit codes: 0 = Completed, 2 = other terminal, 3 = timeout
    #[arg(short = 'f', long)]
    pub follow: bool,
    /// Stop following after this duration if the job is still running (exit code 3)
    #[arg(long)]
    pub timeout: Option<String>,
    /// Colorize output: auto|always|never
    #[arg(long, default_value = "auto")]
    pub color: String,
}

#[derive(Debug, Args)]
pub struct JobWatchCliArgs {
    /// Job object name
    pub name: String,
    /// Stop watching after this duration if the job is still running (exit code 3)
    #[arg(long)]
    pub timeout: Option<String>,
}

#[derive(Debug, Args)]
pub struct JobRetryCliArgs {
    #[command(flatten)]
    pub retry: RetryArgs,
    /// Wait for the retried run to finish (ignores the previous completion)
    #[arg(long)]
    pub wait: bool,
    /// Timeout used with --wait (e.g. 60s, 30m, 2h)
    #[arg(long)]
    pub timeout: Option<String>,
}

#[derive(Debug, Subcommand)]
#[allow(clippy::large_enum_variant)]
pub enum JobCommand {
    /// Start a new Job on an agent (creates a Job object via the kubeadp server)
    Start(JobStartCliArgs),
    /// List Jobs
    List(JobListCliArgs),
    /// Get a Job by name; a job that did not complete prints its cause and exits 1
    Get(JobGetCliArgs),
    /// Stream or print a Job's logs
    Logs(JobLogsCliArgs),
    /// Stream a Job's events live (SSE); exit 0 = Completed, 2 = other terminal, 3 = timeout
    Watch(JobWatchCliArgs),
    /// Wait for Job(s) to reach a terminal state; exit 0 = Completed, 2 = other terminal, 3 = timeout
    Wait(WaitArgs),
    /// Show git diff inside the Job's worktree
    Diff(DiffArgs),
    /// Print the final report (result) of a finished Job; a job that did not complete exits 1 and prints the recorded cause
    Result(ResultArgs),
    /// List files in a Job's worktree
    Files(FilesArgs),
    /// Print a file from a Job's worktree
    Cat(CatArgs),
    /// Export a Job's committed result (patch or tar)
    Export(ExportArgs),
    /// Commit uncommitted changes in a Job's worktree
    Commit(CommitArgs),
    /// Discard untracked files in a Job's worktree
    Discard(DiscardArgs),
    /// Clean a Job's worktree and metadata
    Clean(CleanArgs),
    /// Create a plan-mode review Job over a Job's worktree diff
    Review(ReviewArgs),
    /// Send a message to a Job
    Message(MessageArgs),
    /// Retry a Job continuing the previous conversation
    Retry(JobRetryCliArgs),
    /// Stop a running Job
    Stop { name: String },
    /// Delete a Job object
    Delete { name: String },
    /// Interrupt a running Job
    Interrupt(JobIdArg),
    /// Pause or resume a Job
    Pause(PauseArgs),
    /// Fork a Job's worktree into a new Job
    Fork(ForkArgs),
    /// Compact a Job's conversation context
    Compact(JobIdArg),
    /// Revert a Job's worktree (or unrevert with an empty message)
    Revert(RevertArgs),
    /// Show a Job's todo list
    Todo(JobIdArg),
    /// Override quota for a Job
    QuotaOverride { name: String },
}

impl KubeadpCli {
    /// Execute any `kubeadp-cli` command against the kubeadp server REST API.
    pub fn execute(self) -> anyhow::Result<()> {
        let global_json = self.global_opts.json;
        let eff_output = |o: OutputFormat| if global_json { OutputFormat::Json } else { o };
        match self.command {
            TopCommand::Config { command } => {
                let token_flag_passed =
                    self.token.is_some() && args_include_token_flag(std::env::args_os());
                run_config_command(command, global_json, token_flag_passed)
            }
            TopCommand::Auth { command } => {
                let flag_token = if args_include_token_flag(std::env::args_os()) {
                    self.token.as_deref()
                } else {
                    None
                };
                run_auth_command(
                    command,
                    flag_token,
                    self.server.as_deref(),
                    self.namespace.as_deref(),
                    global_json,
                )
            }
            TopCommand::Get(args) => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                let kind = ResourceKind::parse(&args.resource)?;
                crate::cli::cluster::run_get(
                    &client,
                    kind,
                    args.name.as_deref(),
                    &ns,
                    args.all_namespaces,
                    eff_output(args.output),
                    args.watch,
                )
            }
            TopCommand::Describe(args) => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                let kind = ResourceKind::parse(&args.resource)?;
                crate::cli::cluster::run_get(
                    &client,
                    kind,
                    Some(&args.name),
                    &ns,
                    false,
                    eff_output(args.output),
                    false,
                )
            }
            TopCommand::List(args) => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                let kind = ResourceKind::parse(&args.resource)?;
                crate::cli::cluster::run_get(
                    &client,
                    kind,
                    None,
                    &ns,
                    args.all_namespaces,
                    eff_output(args.output),
                    false,
                )
            }
            TopCommand::Agent { command } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                run_agent_command(&client, &ns, command, self.global_opts.yes)
            }
            TopCommand::Cronjob { command } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                let (name, action) = match command {
                    CronjobCommand::Trigger { name } => (name, "trigger"),
                    CronjobCommand::Suspend { name } => (name, "suspend"),
                    CronjobCommand::Resume { name } => (name, "resume"),
                };
                let v = client.post_json(
                    &format!("/api/v1/namespaces/{}/cronjobs/{}/{}", ns, name, action),
                    None,
                )?;
                println!("{}", serde_json::to_string_pretty(&v)?);
                Ok(())
            }
            TopCommand::Session { command } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(&server, tok, ca_bundle.as_deref())?;
                run_session_command(
                    &client,
                    &server,
                    &ns,
                    self.agent.as_deref(),
                    command,
                    self.global_opts.yes,
                    global_json,
                )
            }
            TopCommand::Team { command } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                match command {
                    TeamCommand::Ls => crate::cli::cluster::run_get(
                        &client,
                        ResourceKind::Teams,
                        None,
                        &ns,
                        false,
                        eff_output(OutputFormat::Table),
                        false,
                    ),
                    TeamCommand::Describe { group } => crate::cli::cluster::run_get(
                        &client,
                        ResourceKind::Teams,
                        Some(&group),
                        &ns,
                        false,
                        eff_output(OutputFormat::Yaml),
                        false,
                    ),
                }
            }
            TopCommand::Template { command } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                match command {
                    TemplateCommand::Get(args) => crate::cli::cluster::run_get(
                        &client,
                        ResourceKind::Templates,
                        args.name.as_deref(),
                        &ns,
                        args.all_namespaces,
                        eff_output(args.output),
                        args.watch,
                    ),
                    TemplateCommand::Describe(args) => crate::cli::cluster::run_get(
                        &client,
                        ResourceKind::Templates,
                        Some(&args.name),
                        &ns,
                        false,
                        eff_output(args.output),
                        false,
                    ),
                }
            }
            TopCommand::A2a { command } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                run_a2a_command(&client, &ns, command, global_json)
            }
            TopCommand::Job { command } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok =
                    auth::resolve_bearer_token(self.token.as_deref(), self.server.as_deref())?
                        .map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                run_job_command(
                    &client,
                    &ns,
                    self.agent.as_deref(),
                    *command,
                    self.global_opts.yes,
                    global_json,
                )
            }
            TopCommand::Completion => {
                print_completion();
                Ok(())
            }
            TopCommand::Version => {
                println!("{}", format_version(cli_version(), global_json)?);
                Ok(())
            }
        }
    }
}

fn run_agent_command(
    client: &ClusterClient,
    ns: &str,
    command: AgentCommand,
    yes: bool,
) -> anyhow::Result<()> {
    let base = |name: &str| format!("/api/v1/namespaces/{}/agents/{}", ns, name);
    match command {
        AgentCommand::Suspend { name } => {
            let v = client.post_json(&format!("{}/suspend", base(&name)), None)?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Resume { name } => {
            let v = client.post_json(&format!("{}/resume", base(&name)), None)?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Quota { name } => {
            let v = client.get_json(&format!("{}/quota", base(&name)))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::QuotaRefresh { name } => {
            let v = client.post_json(&format!("{}/quota/refresh", base(&name)), None)?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Info { name } => {
            let v = client.get_json(&format!("{}/worker/info", base(&name)))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Models { name } => {
            let v = client.get_json(&format!("{}/worker/models", base(&name)))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Projects { name } => {
            let v = client.get_json(&format!("{}/worker/projects", base(&name)))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Gc { name, args } => {
            if !args.dry_run {
                confirm_deletion(
                    yes,
                    "Run garbage collection (remove stale terminal jobs and their worktrees)?",
                )?;
            }
            let body = gc_body(&args);
            let v = client.post_json(&format!("{}/worker/gc", base(&name)), Some(&body))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Init { name, args } => {
            let body = init_body(&args);
            let v = client.post_json(&format!("{}/worker/init", base(&name)), Some(&body))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Repair { name, args } => {
            if !args.all {
                return Err(anyhow::anyhow!(
                    "the server repairs all jobs of an agent: pass --all"
                ));
            }
            let v = client.post_json(&format!("{}/worker/jobs/repair", base(&name)), None)?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Auth { name, action, code } => {
            let worker = format!("{}/worker", base(&name));
            let v = match action.to_ascii_lowercase().as_str() {
                "status" => client.get_json(&format!("{}/auth/status", worker))?,
                "methods" => client.get_json(&format!("{}/auth/methods", worker))?,
                "start" => client.post_json(&format!("{}/auth/start", worker), None)?,
                "code" => {
                    let c =
                        code.ok_or_else(|| anyhow::anyhow!("--code is required for action=code"))?;
                    client.post_json(
                        &format!("{}/auth/code", worker),
                        Some(&json!({ "code": c })),
                    )?
                }
                "cancel" => client.post_json(&format!("{}/auth/cancel", worker), None)?,
                other => {
                    return Err(anyhow::anyhow!(
                        "unknown auth action '{}'; expected status|methods|start|code|cancel",
                        other
                    ))
                }
            };
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::AuthCancel { name } => {
            let v = client.post_json(&format!("{}/worker/auth/cancel", base(&name)), None)?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        AgentCommand::Attach { name } => {
            crate::cli::terminal::attach_terminal(
                client,
                &format!("{}/terminal", base(&name)),
                false,
            )?;
        }
    }
    Ok(())
}

#[allow(clippy::too_many_arguments)]
fn run_session_command(
    client: &ClusterClient,
    server: &str,
    ns: &str,
    agent: Option<&str>,
    command: SessionCommand,
    yes: bool,
    global_json: bool,
) -> anyhow::Result<()> {
    let eff_output = |o: OutputFormat| if global_json { OutputFormat::Json } else { o };
    match command {
        SessionCommand::Ls => crate::cli::cluster::run_get(
            client,
            ResourceKind::Sessions,
            None,
            ns,
            false,
            eff_output(OutputFormat::Table),
            false,
        )?,
        SessionCommand::Get { name } => crate::cli::cluster::run_get(
            client,
            ResourceKind::Sessions,
            Some(&name),
            ns,
            false,
            eff_output(OutputFormat::Yaml),
            false,
        )?,
        SessionCommand::Apply(args) => {
            let agent_name = agent.ok_or_else(|| {
                anyhow::anyhow!(
                    "--agent <NAME> is required to create a session (the agent that hosts it)"
                )
            })?;
            let mut body = json!({
                "displayName": args.display_name,
                "agentName": agent_name,
                "project": args.project,
                "model": args.model,
            });
            for (field, value) in [
                ("name", &args.name),
                ("repository", &args.repository),
                ("baseBranch", &args.base_branch),
            ] {
                if let Some(value) = value {
                    body[field] = Value::String(value.clone());
                }
            }
            let v = client.post_json(
                &format!("/api/v1/namespaces/{}/agentsessions/", ns),
                Some(&body),
            )?;
            let created = v.get("name").and_then(Value::as_str).unwrap_or("");
            println!(
                "{}",
                format_session_apply(&v, created, agent_name, global_json)?
            );
        }
        SessionCommand::Files { name, path, depth } => print_files(
            client,
            &format!("/api/v1/namespaces/{ns}/agentsessions/{name}"),
            path,
            depth,
        )?,
        SessionCommand::Cat {
            name,
            path,
            lines,
            max_bytes,
        } => print_file(
            client,
            &format!("/api/v1/namespaces/{ns}/agentsessions/{name}"),
            &path,
            lines.as_deref(),
            max_bytes,
        )?,
        SessionCommand::Delete { name } => {
            confirm_deletion(yes, &format!("Delete session \"{}\"?", name))?;
            let v =
                client.delete_json(&format!("/api/v1/namespaces/{}/agentsessions/{}", ns, name))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        SessionCommand::Start { name } => {
            let v = client.post_json(
                &format!("/api/v1/namespaces/{}/agentsessions/{}/start", ns, name),
                None,
            )?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        SessionCommand::Stop { name } => {
            let v = client.post_json(
                &format!("/api/v1/namespaces/{}/agentsessions/{}/stop", ns, name),
                None,
            )?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        SessionCommand::Restart { name } => {
            let v = client.post_json(
                &format!("/api/v1/namespaces/{}/agentsessions/{}/restart", ns, name),
                None,
            )?;
            println!("{}", serde_json::to_string_pretty(&v)?);
            if v.get("phase").and_then(Value::as_str) == Some("Restarting") {
                eprintln!(
                    "Restart accepted for session '{}'; follow status with `kubeadp-cli session get {} -n {}`.",
                    name, name, ns
                );
            }
        }
        SessionCommand::Message { name, message } => {
            let v = client.post_json(
                &format!("/api/v1/namespaces/{}/agentsessions/{}/message", ns, name),
                Some(&json!({ "text": message })),
            )?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        SessionCommand::Logs { name } => {
            let text = client.get_text(&format!(
                "/api/v1/namespaces/{}/agentsessions/{}/log",
                ns, name
            ))?;
            for line in text.lines() {
                if let Some(rendered) = format_session_log_line(line, global_json) {
                    println!("{}", rendered);
                }
            }
        }
        SessionCommand::Attach { name, write } => {
            let mode = if write { "rw" } else { "ro" };
            crate::cli::terminal::attach_terminal(
                client,
                &format!(
                    "/api/v1/namespaces/{}/agentsessions/{}/terminal?mode={}",
                    ns, name, mode
                ),
                !write,
            )?;
        }
        SessionCommand::Share {
            name,
            expires_in,
            allowed_ips,
            allow_typing,
            output,
        } => {
            if allow_typing {
                confirm_deletion(
                    yes,
                    &format!(
                        "Allow everybody with the link to type into session \"{}\"?",
                        name
                    ),
                )?;
            }
            let body = build_session_share_body(expires_in.as_deref(), &allowed_ips, allow_typing);
            let path = format!("/api/v1/namespaces/{}/agentsessions/{}/share", ns, name);
            client.post_json(&path, Some(&body))?;
            let v = client.get_json(&path)?;
            if global_json || output == "json" {
                println!("{}", serde_json::to_string_pretty(&v)?);
            } else {
                println!("{}", format_session_share_text(server, &v));
            }
        }
        SessionCommand::Unshare { name, output } => {
            confirm_deletion(
                yes,
                &format!(
                    "Disable the share link of session \"{}\"? The current shared URL stops working and cannot be restored.",
                    name
                ),
            )?;
            let path = format!("/api/v1/namespaces/{}/agentsessions/{}/share", ns, name);
            let v = client.delete_json(&path)?;
            if global_json || output == "json" {
                println!("{}", serde_json::to_string_pretty(&v)?);
            } else {
                println!("State: disabled");
            }
        }
    }
    Ok(())
}

fn run_job_command(
    client: &ClusterClient,
    ns: &str,
    agent: Option<&str>,
    command: JobCommand,
    yes: bool,
    global_json: bool,
) -> anyhow::Result<()> {
    let eff_output = |o: OutputFormat| if global_json { OutputFormat::Json } else { o };
    let job_path = |name: &str| format!("/api/v1/namespaces/{}/jobs/{}", ns, urlencode(name));
    match command {
        JobCommand::Start(args) => {
            let agent_name = agent
                .ok_or_else(|| anyhow::anyhow!("--agent <NAME> is required to start a job"))?;
            let cwd = std::env::current_dir()?;
            let body =
                operator_start_job_body(agent_name, &args.start, args.repository.as_deref(), &cwd)?;
            if args.dry_run {
                println!(
                    "{}",
                    render_item_value(&body, eff_output(args.output), Some(ResourceKind::Jobs))?
                );
                return Ok(());
            }
            let v = start_job_with_idempotency(
                client,
                ns,
                &body,
                args.start.idempotency_key.as_deref(),
            )?;
            let created_name = v
                .get("name")
                .or_else(|| v.get("metadata").and_then(|m| m.get("name")))
                .and_then(Value::as_str)
                .map(ToString::to_string);
            println!(
                "{}",
                render_item_value(&v, eff_output(args.output), Some(ResourceKind::Jobs))?
            );
            if args.wait {
                let name = created_name.ok_or_else(|| {
                    anyhow::anyhow!("server response did not include the created Job name")
                })?;
                let code = wait_for_jobs(client, ns, &[name], false, args.timeout.as_deref())?;
                if code != 0 {
                    return Err(CliExit(code).into());
                }
            }
        }
        JobCommand::List(args) => {
            crate::cli::cluster::run_get(
                client,
                ResourceKind::Jobs,
                None,
                ns,
                args.all_namespaces,
                eff_output(args.output),
                false,
            )?;
        }
        JobCommand::Get(args) => {
            let output = eff_output(args.output);
            crate::cli::cluster::run_get(
                client,
                ResourceKind::Jobs,
                Some(&args.name),
                ns,
                false,
                output,
                false,
            )?;
            // A job that did not complete says why: the terminal condition
            // message carries the recorded cause (the worker reports it as
            // the job's reason). JSON/YAML output already carries it.
            if !matches!(output, OutputFormat::Json | OutputFormat::Yaml) {
                let val = client.get_json(&ClusterClient::get_path(
                    ResourceKind::Jobs,
                    ns,
                    &args.name,
                ))?;
                if let Some(message) = crate::cli::cluster::job_terminal_cause(&val) {
                    println!("Reason: {message}");
                    return Err(CliExit(1).into());
                }
            }
        }
        JobCommand::Logs(args) => {
            if args.follow {
                let deadline = timeout_deadline(args.timeout.as_deref())?;
                let code = stream_job_logs(client, ns, &args.name, &args.color, deadline)?;
                if code != 0 {
                    return Err(CliExit(code).into());
                }
            } else {
                let text =
                    client.get_text(&format!("{}/logs?follow=false", job_path(&args.name)))?;
                print!("{}", strip_sse_to_lines(&text, &args.color));
            }
        }
        JobCommand::Watch(args) => {
            let deadline = timeout_deadline(args.timeout.as_deref())?;
            let code = stream_job_events(client, ns, &args.name, deadline, global_json)?;
            if code != 0 {
                return Err(CliExit(code).into());
            }
        }
        JobCommand::Wait(args) => {
            let code = wait_for_jobs(client, ns, &args.job_ids, args.any, args.timeout.as_deref())?;
            if code != 0 {
                return Err(CliExit(code).into());
            }
        }
        JobCommand::Diff(args) => {
            let mut path = format!("{}/diff", job_path(&args.job_id));
            if args.stat {
                path.push_str("?stat=true");
            }
            let text = client.get_text(&path)?;
            print!("{}", text);
        }
        JobCommand::Result(args) => {
            let v = client.get_json(&format!("{}/report", job_path(&args.job_id)))?;
            if global_json {
                println!("{}", serde_json::to_string_pretty(&v)?);
            } else if let Some(report) = v.get("report").and_then(Value::as_str) {
                if !report.is_empty() {
                    println!("{}", report);
                }
            } else {
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            // A job that did not complete is a non-zero exit and says why:
            // the recorded cause (reason), or the agent's error text.
            if !global_json {
                let failed = v.get("status").and_then(Value::as_str).is_some_and(|s| {
                    matches!(
                        s,
                        "failed" | "incomplete" | "quota-exhausted" | "self-terminated" | "killed"
                    )
                });
                if failed {
                    let cause = ["reason", "error"]
                        .iter()
                        .find_map(|k| v.get(*k).and_then(Value::as_str))
                        .filter(|s| !s.trim().is_empty());
                    match (v.get("status").and_then(Value::as_str), cause) {
                        (Some("killed"), Some(reason)) => {
                            // Same line the local worker prints: the kill
                            // reason, not an agent error.
                            eprintln!("Job ended: {reason}");
                        }
                        (Some("killed"), None) => {}
                        (_, Some(cause)) => {
                            eprintln!("Error reported by agent: {cause}");
                        }
                        (_, None) => {}
                    }
                    return Err(CliExit(1).into());
                }
            }
        }
        JobCommand::Files(args) => {
            print_files(client, &job_path(&args.job_id), args.path, args.depth)?
        }
        JobCommand::Cat(args) => print_file(
            client,
            &job_path(&args.job_id),
            &args.path,
            args.lines.as_deref(),
            args.max_bytes,
        )?,
        JobCommand::Export(args) => {
            let mut qs = Vec::new();
            if args.tar {
                qs.push("format=tar".to_string());
            } else {
                qs.push("format=patch".to_string());
            }
            let path = format!("{}/export?{}", job_path(&args.job_id), qs.join("&"));
            let bytes = client.get_bytes(&path)?;
            if let Some(out) = &args.out {
                std::fs::write(out, &bytes)?;
                println!("{}", format_job_export_out(out, bytes.len(), global_json)?);
            } else {
                std::io::stdout().write_all(&bytes)?;
            }
        }
        JobCommand::Commit(args) => {
            let mut body = json!({});
            let obj = body.as_object_mut().expect("object literal");
            if let Some(m) = &args.message {
                obj.insert("message".to_string(), json!(m));
            }
            if !args.only.is_empty() {
                obj.insert("only".to_string(), json!(args.only));
            }
            if !args.exclude.is_empty() {
                obj.insert("exclude".to_string(), json!(args.exclude));
            }
            let v = client.post_json(&format!("{}/commit", job_path(&args.job_id)), Some(&body))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Discard(args) => {
            confirm_deletion(
                yes,
                &format!("Discard untracked files from job \"{}\"?", args.job_id),
            )?;
            let body = json!({ "files": args.paths });
            let v =
                client.post_json(&format!("{}/discard", job_path(&args.job_id)), Some(&body))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Clean(args) => {
            confirm_deletion(
                yes,
                &format!("Clean worktree and metadata for job \"{}\"?", args.job_id),
            )?;
            let body = json!({ "force": args.force, "purge_log": args.purge_log });
            let v = client.post_json(&format!("{}/clean", job_path(&args.job_id)), Some(&body))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Review(args) => {
            let mut body = json!({});
            let obj = body.as_object_mut().expect("object literal");
            if let Some(m) = &args.reviewer_model {
                obj.insert("reviewer_model".to_string(), json!(m));
            }
            let v = client.post_json(&format!("{}/review", job_path(&args.job_id)), Some(&body))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Message(args) => {
            let cwd = std::env::current_dir()?;
            let text = resolve_prompt(&args.message, &cwd)?;
            let body = json!({ "text": text });
            let v =
                client.post_json(&format!("{}/message", job_path(&args.job_id)), Some(&body))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Retry(args) => {
            let cwd = std::env::current_dir()?;
            let baseline = if args.wait {
                client
                    .get_json(&job_path(&args.retry.job_id))
                    .ok()
                    .map(|v| {
                        let mut m = std::collections::HashMap::new();
                        m.insert(
                            args.retry.job_id.clone(),
                            JobWaitBaseline {
                                finished_at: job_finished_at(&v),
                                retry_count: job_retry_count(&v),
                            },
                        );
                        m
                    })
            } else {
                None
            };
            let body = retry_body(&args.retry, &cwd)?;
            let v = client.post_json(
                &format!("{}/retry", job_path(&args.retry.job_id)),
                Some(&body),
            )?;
            println!("{}", serde_json::to_string_pretty(&v)?);
            if args.wait {
                let code = wait_for_jobs_with_baseline(
                    client,
                    ns,
                    &[args.retry.job_id],
                    false,
                    args.timeout.as_deref(),
                    baseline.as_ref(),
                    Duration::from_secs(2),
                )?;
                if code != 0 {
                    return Err(CliExit(code).into());
                }
            }
        }
        JobCommand::Stop { name } => {
            let v = client.post_json(&format!("{}/stop", job_path(&name)), None)?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Delete { name } => {
            confirm_deletion(yes, &format!("Delete job \"{}\"?", name))?;
            let v = client.delete_json(&job_path(&name))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Interrupt(args) => {
            let v = client.post_json(&format!("{}/interrupt", job_path(&args.job_id)), None)?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Pause(args) => {
            let (action, mut body) = if args.paused {
                ("pause", json!({ "paused": true }))
            } else {
                ("resume", json!({}))
            };
            if let Some(prompt) = &args.prompt {
                if args.paused {
                    anyhow::bail!("--prompt goes with --paused false: a paused job starts no turn");
                }
                body["prompt"] = json!(resolve_prompt(prompt, &std::env::current_dir()?)?);
            }
            let v = client.post_json(
                &format!("{}/{}", job_path(&args.job_id), action),
                Some(&body),
            )?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Fork(args) => {
            let mut body = json!({});
            if let Some(prompt) = &args.prompt {
                let cwd = std::env::current_dir()?;
                body["prompt"] = json!(resolve_prompt(prompt, &cwd)?);
            }
            if let Some(model) = &args.model {
                body["model"] = json!(model);
            }
            let v = client.post_json(&format!("{}/fork", job_path(&args.job_id)), Some(&body))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Compact(args) => {
            let v = client.post_json(&format!("{}/compact", job_path(&args.job_id)), None)?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Revert(args) => {
            let (action, body) = if args.commit.is_empty() {
                ("unrevert", json!({}))
            } else {
                ("revert", json!({ "commit": args.commit }))
            };
            let v = client.post_json(
                &format!("{}/{}", job_path(&args.job_id), action),
                Some(&body),
            )?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::Todo(args) => {
            let v = client.get_json(&format!("{}/todo", job_path(&args.job_id)))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        JobCommand::QuotaOverride { name } => {
            let v = client.post_json(&format!("{}/quota-override", job_path(&name)), None)?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
    }
    Ok(())
}

fn timeout_deadline(timeout: Option<&str>) -> anyhow::Result<Option<Instant>> {
    match timeout {
        None => Ok(None),
        Some(s) => {
            let secs = parse_duration_secs(s).ok_or_else(|| {
                anyhow::anyhow!("invalid --timeout duration {:?} (e.g. 60s, 30m, 2h)", s)
            })?;
            Ok(Some(Instant::now() + Duration::from_secs(secs)))
        }
    }
}

/// Map a Job phase string to the documented exit code when terminal.
fn terminal_exit_code(phase: &str) -> Option<i32> {
    match phase {
        "Completed" | "done" => Some(0),
        "Failed" | "failed" | "Stopped" | "killed" | "self-terminated" | "incomplete"
        | "quota-exhausted" | "lost" => Some(2),
        _ => None,
    }
}

fn job_phase(val: &Value) -> Option<&str> {
    val.get("phase").and_then(Value::as_str).or_else(|| {
        val.get("status")
            .and_then(|s| s.get("phase"))
            .and_then(Value::as_str)
    })
}

fn job_worker_status(val: &Value) -> Option<&str> {
    val.get("worker")
        .and_then(|w| w.get("status"))
        .and_then(Value::as_str)
        .or_else(|| {
            val.get("status")
                .and_then(|s| s.get("worker"))
                .and_then(|w| w.get("status"))
                .and_then(Value::as_str)
        })
}

fn job_has_stopped_condition(val: &Value) -> bool {
    let conds = val.get("conditions").and_then(Value::as_array).or_else(|| {
        val.get("status")
            .and_then(|s| s.get("conditions"))
            .and_then(Value::as_array)
    });
    let Some(conds) = conds else {
        return false;
    };
    conds.iter().any(|c| {
        c.get("type").and_then(Value::as_str) == Some("Stopped")
            && c.get("status").and_then(Value::as_str) == Some("True")
    })
}

/// Determine the exit code for a full Job JSON response from the kubeadp
/// server, checking `conditions` (`Stopped`), `worker.status`, and `phase`.
/// Returns `Some(0)` only for a genuinely completed job, `Some(2)` for failed,
/// stopped, timed-out, quota-exhausted, killed, self-terminated, incomplete, or
/// lost jobs, and `None` while the job is still non-terminal.
fn job_terminal_exit_code(val: &Value) -> Option<i32> {
    // The phase decides whether the Job has ended: the worker status alone may
    // be the end of an attempt that the controller is about to retry.
    let by_phase = job_phase(val).and_then(terminal_exit_code)?;
    let worker_failed = matches!(
        job_worker_status(val),
        Some("failed" | "killed" | "self-terminated" | "incomplete" | "quota-exhausted" | "lost")
    );
    if worker_failed || job_has_stopped_condition(val) {
        return Some(2);
    }
    Some(by_phase)
}

/// Snapshot of a Job's terminal/retry state used to prevent `job wait`
/// immediately after `job retry` from mistaking the previous completion for the
/// retried run's completion.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
struct JobWaitBaseline {
    finished_at: Option<String>,
    retry_count: Option<u64>,
}

fn job_finished_at(val: &Value) -> Option<String> {
    val.get("finishedAt")
        .or_else(|| val.get("worker").and_then(|w| w.get("finishedAt")))
        .or_else(|| val.get("status").and_then(|s| s.get("completionTime")))
        .or_else(|| {
            val.get("status")
                .and_then(|s| s.get("worker"))
                .and_then(|w| w.get("finishedAt"))
        })
        .and_then(Value::as_str)
        .map(ToString::to_string)
}

fn job_retry_count(val: &Value) -> Option<u64> {
    val.get("worker")
        .and_then(|w| w.get("retryCount"))
        .or_else(|| {
            val.get("status")
                .and_then(|s| s.get("worker"))
                .and_then(|w| w.get("retryCount"))
        })
        .and_then(Value::as_u64)
}

fn is_stale_after_retry(val: &Value, baseline: &JobWaitBaseline) -> bool {
    if let Some(prev_rc) = baseline.retry_count {
        if let Some(cur_rc) = job_retry_count(val) {
            if cur_rc <= prev_rc {
                return true;
            }
        }
    }
    if let Some(prev_fin) = baseline.finished_at.as_deref() {
        if job_finished_at(val).as_deref() == Some(prev_fin) {
            return true;
        }
    }
    false
}

/// Poll `GET /api/v1/namespaces/{ns}/jobs/{name}` until terminal state or timeout.
/// Transient errors (network/IO, 429, 502, 503, 504) are logged to stderr and
/// retried until the timeout; permanent errors (401, 403, 404, etc.) abort
/// immediately.
/// Exit codes: 0 = all Completed, 2 = terminal non-Completed, 3 = timeout.
fn wait_for_jobs(
    client: &ClusterClient,
    ns: &str,
    names: &[String],
    any: bool,
    timeout: Option<&str>,
) -> anyhow::Result<i32> {
    wait_for_jobs_with_baseline(
        client,
        ns,
        names,
        any,
        timeout,
        None,
        Duration::from_secs(2),
    )
}

fn wait_for_jobs_with_baseline(
    client: &ClusterClient,
    ns: &str,
    names: &[String],
    any: bool,
    timeout: Option<&str>,
    baselines: Option<&std::collections::HashMap<String, JobWaitBaseline>>,
    poll_interval: Duration,
) -> anyhow::Result<i32> {
    let deadline = timeout_deadline(timeout)?;
    loop {
        let mut all_done = true;
        let mut any_failed = false;
        for name in names {
            let path = format!("/api/v1/namespaces/{}/jobs/{}", ns, urlencode(name));
            let val = match client.get_json(&path) {
                Ok(v) => v,
                Err(err) if is_retryable_error(&err) => {
                    eprintln!(
                        "kubeadp-cli: transient error waiting for job '{}': {err}; retrying",
                        name
                    );
                    all_done = false;
                    continue;
                }
                Err(err) => return Err(err),
            };
            if let Some(bl) = baselines.and_then(|m| m.get(name)) {
                if is_stale_after_retry(&val, bl) {
                    all_done = false;
                    continue;
                }
            }
            if let Some(code) = job_terminal_exit_code(&val) {
                if any {
                    return Ok(code);
                }
                if code != 0 {
                    any_failed = true;
                }
            } else {
                all_done = false;
            }
        }
        if all_done {
            return Ok(if any_failed { 2 } else { 0 });
        }
        if let Some(dl) = deadline {
            if Instant::now() >= dl {
                return Ok(3);
            }
        }
        thread::sleep(poll_interval);
    }
}

fn is_io_timeout(err: &std::io::Error) -> bool {
    matches!(
        err.kind(),
        std::io::ErrorKind::TimedOut | std::io::ErrorKind::WouldBlock
    )
}

fn stream_read_timeout(deadline: Option<Instant>) -> Option<Duration> {
    match deadline {
        Some(dl) => {
            let now = Instant::now();
            if now >= dl {
                return Some(Duration::from_millis(50));
            }
            Some(dl.duration_since(now).min(Duration::from_secs(1)))
        }
        None => Some(Duration::from_secs(5)),
    }
}

/// Query the job status and return its terminal exit code (0/2) when the job
/// has finished, or `None` while it is still running.
fn streaming_job_code(
    client: &ClusterClient,
    status_path: &str,
    name: &str,
) -> anyhow::Result<Option<i32>> {
    match client.get_json(status_path) {
        Ok(val) => Ok(job_terminal_exit_code(&val)),
        Err(err) if is_retryable_error(&err) => {
            eprintln!(
                "kubeadp-cli: transient error checking job '{}': {err}; retrying",
                name
            );
            Ok(None)
        }
        Err(err) => Err(err),
    }
}

/// Shared streaming loop for `job logs --follow` and `job watch`.
///
/// Reads the byte stream on a single connection. A read timeout is only a
/// chance to re-check the deadline and, roughly every 5s, the job state; it
/// never drops the connection and never loses partial bytes mid-line (partial
/// data stays buffered until the next chunk). A new connection is opened only
/// when the server actually closed the stream (EOF) or a non-timeout error
/// occurs, and only while the job is still running.
fn stream_follow(
    client: &ClusterClient,
    stream_path: &str,
    status_path: &str,
    name: &str,
    msgs: (&str, &str),
    deadline: Option<Instant>,
    mut on_line: impl FnMut(&str, &mut usize, &mut usize),
) -> anyhow::Result<i32> {
    let (stream_verb, interrupt_msg) = msgs;
    let mut emitted = 0usize;
    loop {
        if let Some(dl) = deadline {
            if Instant::now() >= dl {
                return Ok(3);
            }
        }
        let rt = stream_read_timeout(deadline);
        let mut reader = match client.stream_get_with_read_timeout(stream_path, rt) {
            Ok(r) => r,
            Err(err) if is_retryable_error(&err) => {
                eprintln!(
                    "kubeadp-cli: transient error {} for job '{}': {err}; reconnecting",
                    stream_verb, name
                );
                if let Some(dl) = deadline {
                    if Instant::now() >= dl {
                        return Ok(3);
                    }
                }
                thread::sleep(Duration::from_millis(250));
                continue;
            }
            Err(err) => return Err(err),
        };
        let mut seen_this_conn = 0usize;
        let mut buf: Vec<u8> = Vec::new();
        let mut chunk = [0u8; 4096];
        let mut last_state_check = Instant::now();
        'conn: loop {
            if let Some(dl) = deadline {
                if Instant::now() >= dl {
                    return Ok(3);
                }
            }
            match reader.read(&mut chunk) {
                Ok(0) => {
                    break 'conn;
                }
                Ok(n) => {
                    buf.extend_from_slice(&chunk[..n]);
                    while let Some(pos) = buf.iter().position(|&b| b == b'\n') {
                        let line = String::from_utf8_lossy(&buf[..pos]).into_owned();
                        buf.drain(..=pos);
                        on_line(&line, &mut seen_this_conn, &mut emitted);
                    }
                }
                Err(io_err) if is_io_timeout(&io_err) => {
                    // A read timeout is only a look at the deadline (checked above) and,
                    // roughly every 5s, at the job state. Keep reading on the same
                    // connection; partial bytes stay in `buf`, so nothing is lost even
                    // when the timeout lands mid-line.
                    if last_state_check.elapsed() >= Duration::from_secs(5) {
                        last_state_check = Instant::now();
                        if let Some(code) = streaming_job_code(client, status_path, name)? {
                            return Ok(code);
                        }
                    }
                }
                Err(io_err) => {
                    eprintln!(
                        "kubeadp-cli: {} for job '{}': {io_err}; reconnecting",
                        interrupt_msg, name
                    );
                    break 'conn;
                }
            }
        }

        // Connection closed (EOF) or interrupted: confirm terminal state before
        // returning 0/2; never assume success on EOF. If still running, reconnect
        // on the outer loop without re-printing already-emitted lines.
        if let Some(code) = streaming_job_code(client, status_path, name)? {
            return Ok(code);
        }
        if let Some(dl) = deadline {
            if Instant::now() >= dl {
                return Ok(3);
            }
        }
        thread::sleep(Duration::from_millis(200));
    }
}

/// Stream SSE logs from `GET /api/v1/namespaces/{ns}/jobs/{name}/logs?follow=true`.
/// Enforces `deadline` even on a silent stream, reconnects only if the server
/// closes the stream while the job is still running without re-printing
/// already-emitted lines, and returns 0/2 only after confirming a terminal state.
fn stream_job_logs(
    client: &ClusterClient,
    ns: &str,
    name: &str,
    color: &str,
    deadline: Option<Instant>,
) -> anyhow::Result<i32> {
    let stream_path = format!(
        "/api/v1/namespaces/{}/jobs/{}/logs?follow=true",
        ns,
        urlencode(name)
    );
    let status_path = format!("/api/v1/namespaces/{}/jobs/{}", ns, urlencode(name));
    stream_follow(
        client,
        &stream_path,
        &status_path,
        name,
        ("streaming logs", "log stream interrupted"),
        deadline,
        |line, seen_this_conn, emitted| {
            let rendered = strip_sse_to_lines(line, color);
            if !rendered.is_empty() {
                for out_line in rendered.split_terminator('\n') {
                    *seen_this_conn += 1;
                    if *seen_this_conn > *emitted {
                        println!("{}", out_line);
                        std::io::stdout().flush().ok();
                        *emitted = *seen_this_conn;
                    }
                }
            }
        },
    )
}

/// Stream SSE events from `GET /api/v1/namespaces/{ns}/jobs/{name}/events`.
/// Enforces `deadline` even on a silent stream, reconnects only if the server
/// closes the stream while the job is still running without re-printing
/// already-emitted events, and returns 0/2 only after confirming a terminal state.
fn stream_job_events(
    client: &ClusterClient,
    ns: &str,
    name: &str,
    deadline: Option<Instant>,
    json_mode: bool,
) -> anyhow::Result<i32> {
    let stream_path = format!("/api/v1/namespaces/{}/jobs/{}/events", ns, urlencode(name));
    let status_path = format!("/api/v1/namespaces/{}/jobs/{}", ns, urlencode(name));
    stream_follow(
        client,
        &stream_path,
        &status_path,
        name,
        ("watching", "event stream interrupted"),
        deadline,
        |line, seen_this_conn, emitted| {
            if let Some(data) = line.strip_prefix("data:").map(str::trim) {
                *seen_this_conn += 1;
                if *seen_this_conn > *emitted {
                    if json_mode {
                        println!("{}", data);
                    } else if let Ok(v) = serde_json::from_str::<Value>(data) {
                        let kind = v.get("kind").and_then(Value::as_str).unwrap_or("event");
                        let text = v
                            .get("text")
                            .or_else(|| v.get("message"))
                            .or_else(|| v.get("status"))
                            .and_then(Value::as_str)
                            .unwrap_or(data);
                        println!("[{}] {}", kind, text);
                    } else {
                        println!("{}", data);
                    }
                    std::io::stdout().flush().ok();
                    *emitted = *seen_this_conn;
                }
            }
        },
    )
}

fn resolve_cluster_target(
    flag_server: Option<&str>,
    flag_namespace: Option<&str>,
) -> anyhow::Result<(String, String, Option<String>)> {
    let path = config::config_path()?;
    let cfg = CliConfig::load_from(&path)?;
    let active = cfg.active_context().map(|(_, c)| c);

    let server = flag_server
        .map(ToString::to_string)
        .or_else(|| active.map(|c| c.server.clone()))
        .ok_or_else(|| {
            anyhow::anyhow!(
                "no kubeadp server configured: pass --server <URL>, set KUBEADP_SERVER, or add a context with `kubeadp-cli config context add`"
            )
        })?;

    let namespace = flag_namespace
        .map(ToString::to_string)
        .or_else(|| active.map(|c| c.namespace.clone()))
        .unwrap_or_else(|| "default".to_string());

    let ca_bundle = match flag_server {
        Some(_) => None,
        None => active.and_then(|c| c.ca_bundle.clone()),
    }
    .or_else(|| {
        if server.starts_with("https://") {
            std::env::var("KUBEADP_SERVER_CA_FILE")
                .ok()
                .filter(|s| !s.is_empty())
        } else {
            None
        }
    });

    Ok((server, namespace, ca_bundle))
}

fn format_version(version: &str, json_mode: bool) -> anyhow::Result<String> {
    if json_mode {
        Ok(serde_json::to_string_pretty(
            &json!({ "version": version }),
        )?)
    } else {
        Ok(version.to_string())
    }
}

fn format_json_or_text(val: &Value, text: String, json_mode: bool) -> anyhow::Result<String> {
    if json_mode {
        Ok(serde_json::to_string_pretty(val)?)
    } else {
        Ok(text)
    }
}

fn format_config_view(cfg: &CliConfig, json_mode: bool) -> anyhow::Result<String> {
    if json_mode {
        Ok(serde_json::to_string_pretty(cfg)?)
    } else {
        Ok(toml::to_string_pretty(cfg)?)
    }
}

fn format_context_list(cfg: &CliConfig, json_mode: bool) -> anyhow::Result<String> {
    if json_mode {
        let items: Vec<Value> = cfg
            .contexts
            .iter()
            .map(|(name, ctx)| {
                let current = cfg.current_context.as_deref() == Some(name.as_str());
                json!({
                    "name": name,
                    "current": current,
                    "server": ctx.server,
                    "namespace": ctx.namespace,
                    "auth_method": ctx.auth_method,
                    "ca_bundle": ctx.ca_bundle,
                    "token_file": ctx.token_file,
                })
            })
            .collect();
        return Ok(serde_json::to_string_pretty(&items)?);
    }
    if cfg.contexts.is_empty() {
        Ok("No contexts configured.".to_string())
    } else {
        let lines: Vec<String> = cfg
            .contexts
            .iter()
            .map(|(name, ctx)| {
                let marker = if cfg.current_context.as_deref() == Some(name.as_str()) {
                    "*"
                } else {
                    " "
                };
                format!("{} {}\t{}\t{}", marker, name, ctx.server, ctx.namespace)
            })
            .collect();
        Ok(lines.join("\n"))
    }
}

fn format_session_apply(
    v: &Value,
    created: &str,
    agent_name: &str,
    json_mode: bool,
) -> anyhow::Result<String> {
    let pretty = serde_json::to_string_pretty(v)?;
    if json_mode {
        Ok(pretty)
    } else {
        Ok(format!(
            "Session \"{}\" created on agent \"{}\".\n{}",
            created, agent_name, pretty
        ))
    }
}

fn format_session_log_line(line: &str, json_mode: bool) -> Option<String> {
    if json_mode {
        let trimmed = line.trim();
        if trimmed.is_empty() {
            return None;
        }
        if serde_json::from_str::<Value>(trimmed).is_ok() {
            return Some(trimmed.to_string());
        }
        return serde_json::to_string(&json!({ "line": trimmed })).ok();
    }
    Some(render_session_log_line(line))
}

fn format_job_export_out(out: &str, bytes_len: usize, json_mode: bool) -> anyhow::Result<String> {
    format_json_or_text(
        &json!({ "out": out, "bytes": bytes_len }),
        format!("Exported {} bytes to {}", bytes_len, out),
        json_mode,
    )
}

fn format_a2a_policy_deleted(name: &str, v: &Value, json_mode: bool) -> anyhow::Result<String> {
    format_json_or_text(v, format!("a2apolicy/{name} deleted"), json_mode)
}

fn format_auth_login(
    server: &str,
    user: &str,
    mode: &str,
    ctx_name: &str,
    namespace: &str,
    token_saved: bool,
    json_mode: bool,
) -> anyhow::Result<String> {
    format_json_or_text(
        &json!({
            "server": server.trim(),
            "user": user,
            "auth_mode": mode,
            "context": ctx_name,
            "namespace": namespace.trim(),
            "token_saved": token_saved,
        }),
        format!(
            "Logged in to {} as {} (auth mode: {}, context \"{}\", namespace \"{}\").",
            server.trim(),
            user,
            mode,
            ctx_name,
            namespace.trim()
        ),
        json_mode,
    )
}

fn format_auth_whoami(
    user: &str,
    mode: &str,
    server: &str,
    ns: &str,
    json_mode: bool,
) -> anyhow::Result<String> {
    format_json_or_text(
        &json!({
            "user": user,
            "auth_mode": mode,
            "server": server,
            "namespace": ns,
        }),
        format!(
            "User: {}\nAuth mode: {}\nServer: {}\nNamespace: {}",
            user, mode, server, ns
        ),
        json_mode,
    )
}

fn format_auth_logout(removed: Option<&str>, json_mode: bool) -> anyhow::Result<String> {
    let text = match removed {
        Some(active) => format!("Logged out: removed active context \"{}\".", active),
        None => "No active context configured; nothing to remove.".to_string(),
    };
    format_json_or_text(&json!({ "removed": removed }), text, json_mode)
}

fn format_auth_status(
    res: Option<&auth::ResolvedToken>,
    json_mode: bool,
) -> anyhow::Result<String> {
    match res {
        Some(res) => format_json_or_text(
            &json!({
                "authenticated": true,
                "source": res.source.to_string(),
                "token": "<redacted>",
            }),
            format!("Authenticated (source: {}, token: <redacted>)", res.source),
            json_mode,
        ),
        None => format_json_or_text(
            &json!({ "authenticated": false }),
            "No credential resolved.".to_string(),
            json_mode,
        ),
    }
}

fn args_include_token_flag(args: impl IntoIterator<Item = std::ffi::OsString>) -> bool {
    args.into_iter().any(|a| {
        let s = a.to_string_lossy();
        s == "--token" || s.starts_with("--token=")
    })
}

fn reject_context_add_token(token_flag_passed: bool) -> anyhow::Result<()> {
    if token_flag_passed {
        anyhow::bail!(
            "config context add does not store bearer tokens in config.toml; \
             use `kubeadp-cli auth login <server> --token-file <PATH>` or set KUBEADP_TOKEN / KUBEADP_TOKEN_FILE when running commands"
        );
    }
    Ok(())
}

fn run_config_command(
    cmd: ConfigCommand,
    global_json: bool,
    token_flag_passed: bool,
) -> anyhow::Result<()> {
    let path = config::config_path()?;
    let mut cfg = CliConfig::load_from(&path)?;
    match cmd {
        ConfigCommand::View => {
            println!("{}", format_config_view(&cfg, global_json)?);
        }
        ConfigCommand::Context { command } => match command {
            ContextCommand::List => {
                println!("{}", format_context_list(&cfg, global_json)?);
            }
            ContextCommand::Use { name } => {
                cfg.use_context(&name)?;
                cfg.save_to(&path)?;
                println!(
                    "{}",
                    format_json_or_text(
                        &json!({ "current_context": name }),
                        format!("Switched to context \"{}\".", name),
                        global_json,
                    )?
                );
            }
            ContextCommand::Add {
                name,
                server,
                namespace,
                auth_method,
                ca_bundle,
                use_now,
            } => {
                reject_context_add_token(token_flag_passed)?;
                let method = match auth_method.to_ascii_lowercase().as_str() {
                    "token" => AuthMethod::Token,
                    "kubeconfig" => AuthMethod::Kubeconfig,
                    "oidc" => AuthMethod::Oidc,
                    "none" => AuthMethod::None,
                    other => {
                        return Err(anyhow::anyhow!(
                            "unknown auth-method '{}'; expected token|kubeconfig|oidc|none",
                            other
                        ))
                    }
                };
                cfg.add_or_update(
                    name.clone(),
                    ContextEntry {
                        server: server.clone(),
                        namespace: namespace.clone(),
                        auth_method: method,
                        ca_bundle,
                        token_file: None,
                    },
                    use_now,
                );
                cfg.save_to(&path)?;
                let current = cfg.current_context.as_deref() == Some(name.as_str());
                println!(
                    "{}",
                    format_json_or_text(
                        &json!({
                            "name": name,
                            "server": server,
                            "namespace": namespace,
                            "auth_method": auth_method,
                            "current": current,
                        }),
                        format!("Context \"{}\" saved.", name),
                        global_json,
                    )?
                );
            }
            ContextCommand::Delete { name } => {
                cfg.delete_context(&name)?;
                cfg.save_to(&path)?;
                println!(
                    "{}",
                    format_json_or_text(
                        &json!({
                            "deleted": name,
                            "current_context": cfg.current_context,
                        }),
                        format!("Context \"{}\" deleted.", name),
                        global_json,
                    )?
                );
            }
        },
    }
    Ok(())
}

/// The credential of a login: the token itself and the file it came from.
#[derive(Default)]
struct LoginToken<'a> {
    value: Option<String>,
    file: Option<&'a Path>,
}

fn login_and_save_context(
    path: &Path,
    server: &str,
    name: Option<&str>,
    namespace: &str,
    ca_bundle: Option<&str>,
    auth_method: &str,
    token: LoginToken<'_>,
) -> anyhow::Result<(String, String, String)> {
    use anyhow::Context;
    let server = server.trim();
    if server.is_empty() {
        anyhow::bail!("server URL must not be empty");
    }
    let parsed_method = match auth_method.trim().to_ascii_lowercase().as_str() {
        "token" => AuthMethod::Token,
        "kubeconfig" => AuthMethod::Kubeconfig,
        "oidc" => anyhow::bail!(
            "OIDC login is not supported for CLI contexts; log in through the console or use --auth-method token/kubeconfig"
        ),
        "none" => AuthMethod::None,
        other => anyhow::bail!(
            "invalid auth method {other:?}: expected token, kubeconfig, oidc, or none"
        ),
    };
    let effective_ca = ca_bundle
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(ToString::to_string)
        .or_else(|| {
            if server.starts_with("https://") {
                std::env::var("KUBEADP_SERVER_CA_FILE")
                    .ok()
                    .filter(|s| !s.is_empty())
            } else {
                None
            }
        });
    // The context keeps the path, never the token.
    let token_file = token
        .file
        .map(std::path::absolute)
        .transpose()
        .context("failed to resolve the path of the token file")?;
    let client = ClusterClient::new(server, token.value, effective_ca.as_deref())?;
    let info = client.get_json("/api/v1/info")?;
    let user = info
        .get("auth")
        .and_then(|a| a.get("user"))
        .and_then(|u| u.as_str())
        .filter(|s| !s.is_empty())
        .unwrap_or("anonymous")
        .to_string();
    let mode = info
        .get("auth")
        .and_then(|a| a.get("mode"))
        .and_then(|m| m.as_str())
        .unwrap_or("unknown")
        .to_string();

    let ctx_name = name
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(ToString::to_string)
        .unwrap_or_else(|| {
            server
                .trim_start_matches("https://")
                .trim_start_matches("http://")
                .trim_end_matches('/')
                .replace(['/', ':'], "-")
        });
    let mut cfg = CliConfig::load_from(path)?;
    cfg.add_or_update(
        ctx_name.clone(),
        ContextEntry {
            server: server.to_string(),
            namespace: namespace.trim().to_string(),
            auth_method: parsed_method,
            ca_bundle: effective_ca,
            token_file,
        },
        true,
    );
    cfg.save_to(path)?;
    Ok((ctx_name, user, mode))
}

fn read_login_token(
    auth_method: &str,
    token_file: Option<&Path>,
    token_stdin: bool,
    flag_token: Option<&str>,
) -> anyhow::Result<Option<String>> {
    use anyhow::Context;
    if auth_method.trim().eq_ignore_ascii_case("none") {
        return Ok(None);
    }
    if let Some(p) = token_file {
        let raw = std::fs::read_to_string(p)
            .with_context(|| format!("failed to read token file {}", p.display()))?;
        let tok = raw.trim().to_string();
        if tok.is_empty() {
            anyhow::bail!("token file {} is empty", p.display());
        }
        return Ok(Some(tok));
    }
    if token_stdin {
        use std::io::Read;
        let mut raw = String::new();
        std::io::stdin()
            .read_to_string(&mut raw)
            .context("failed to read token from stdin")?;
        let tok = raw.trim().to_string();
        if tok.is_empty() {
            anyhow::bail!("token read from stdin is empty");
        }
        return Ok(Some(tok));
    }
    // The login names its server itself: never the token of another context.
    Ok(auth::resolve_bearer_token(flag_token, Some(""))?.map(|r| r.token))
}

fn run_auth_command(
    cmd: AuthSubcommand,
    flag_token: Option<&str>,
    flag_server: Option<&str>,
    flag_namespace: Option<&str>,
    global_json: bool,
) -> anyhow::Result<()> {
    match cmd {
        AuthSubcommand::Login {
            server,
            name,
            namespace,
            ca_bundle,
            auth_method,
            token_file,
            token_stdin,
        } => {
            if auth_method.trim().eq_ignore_ascii_case("oidc") {
                anyhow::bail!(
                    "OIDC login is not supported for CLI contexts; log in through the console or use --auth-method token/kubeconfig"
                );
            }
            let token =
                read_login_token(&auth_method, token_file.as_deref(), token_stdin, flag_token)?;
            let path = config::config_path()?;
            let (ctx_name, user, mode) = login_and_save_context(
                &path,
                &server,
                name.as_deref(),
                &namespace,
                ca_bundle.as_deref(),
                &auth_method,
                LoginToken {
                    value: token,
                    file: token_file.as_deref(),
                },
            )?;
            let unsaved = token_stdin
                || (token_file.is_none()
                    && std::env::var_os("KUBEADP_TOKEN").is_none()
                    && flag_token.is_some());
            println!(
                "{}",
                format_auth_login(
                    &server,
                    &user,
                    &mode,
                    &ctx_name,
                    &namespace,
                    !unsaved,
                    global_json,
                )?
            );
            if unsaved {
                if global_json {
                    eprintln!(
                        "The token is not saved. Set KUBEADP_TOKEN or KUBEADP_TOKEN_FILE for the next commands."
                    );
                } else {
                    println!(
                        "The token is not saved. Set KUBEADP_TOKEN or KUBEADP_TOKEN_FILE for the next commands."
                    );
                }
            }
            Ok(())
        }
        AuthSubcommand::Whoami => {
            let (server, ns, ca_bundle) = resolve_cluster_target(flag_server, flag_namespace)?;
            let tok = auth::resolve_bearer_token(flag_token, flag_server)?.map(|r| r.token);
            let client = ClusterClient::new(&server, tok, ca_bundle.as_deref())?;
            let info = client.get_json("/api/v1/info")?;
            let user = info
                .get("auth")
                .and_then(|a| a.get("user"))
                .and_then(|u| u.as_str())
                .filter(|s| !s.is_empty())
                .unwrap_or("anonymous");
            let mode = info
                .get("auth")
                .and_then(|a| a.get("mode"))
                .and_then(|m| m.as_str())
                .unwrap_or("unknown");
            println!(
                "{}",
                format_auth_whoami(user, mode, &server, &ns, global_json)?
            );
            Ok(())
        }
        AuthSubcommand::Logout => {
            let path = config::config_path()?;
            let mut cfg = CliConfig::load_from(&path)?;
            let removed = cfg.current_context.clone();
            if let Some(active) = &removed {
                cfg.delete_context(active)?;
                cfg.save_to(&path)?;
            }
            println!("{}", format_auth_logout(removed.as_deref(), global_json)?);
            Ok(())
        }
        AuthSubcommand::Status | AuthSubcommand::Token => {
            let resolved = auth::resolve_bearer_token(flag_token, flag_server)?;
            println!("{}", format_auth_status(resolved.as_ref(), global_json)?);
            Ok(())
        }
    }
}

fn retry_body(args: &RetryArgs, caller_cwd: &Path) -> anyhow::Result<Value> {
    let mut body = json!({});
    if let Some(prompt) = &args.prompt {
        body["prompt"] = json!(resolve_prompt(prompt, caller_cwd)?);
    }
    if let Some(model) = &args.model {
        body["model"] = json!(model);
    }
    if let Some(flag) = &args.hindsight {
        body["hindsight"] = json!(flag);
    }
    if let Some(query) = &args.hindsight_query {
        body["hindsight_query"] = json!(query);
    }
    if let Some(sync) = args.hindsight_turn_sync {
        body["hindsight_turn_sync"] = json!(sync);
    }
    if let Some(compact) = args.compact_before_retry {
        body["compact"] = json!(compact.as_bool());
    }
    Ok(body)
}

fn gc_body(args: &GcArgs) -> Value {
    let mut body = json!({});
    let obj = body.as_object_mut().expect("object literal");
    if let Some(v) = &args.older_than {
        obj.insert("older_than".to_string(), json!(v));
    }
    if let Some(v) = &args.project {
        obj.insert("project".to_string(), json!(v));
    }
    if let Some(v) = args.max_jobs {
        obj.insert("max_jobs".to_string(), json!(v));
    }
    if args.dry_run {
        obj.insert("dry_run".to_string(), json!(true));
    }
    if args.purge_logs {
        obj.insert("purge_logs".to_string(), json!(true));
    }
    body
}

fn init_body(args: &InitArgs) -> Value {
    let mut body = json!({});
    let obj = body.as_object_mut().expect("object literal");
    if let Some(v) = &args.from_env {
        obj.insert("from_env".to_string(), json!(v));
    }
    if let Some(v) = &args.to {
        obj.insert("to".to_string(), json!(v.to_string_lossy().to_string()));
    }
    if let Some(v) = &args.hindsight_url {
        obj.insert("hindsight_url".to_string(), json!(v));
    }
    if let Some(v) = &args.hindsight_api_key {
        obj.insert("hindsight_api_key".to_string(), json!(v));
    }
    if let Some(v) = &args.hindsight_profile {
        obj.insert("hindsight_profile".to_string(), json!(v));
    }
    body
}

/// Lists the files in the folder of the job or session at `base`.
fn print_files(
    client: &ClusterClient,
    base: &str,
    path: Option<String>,
    depth: Option<u32>,
) -> anyhow::Result<()> {
    let mut query = Vec::new();
    if let Some(path) = path {
        query.push(format!("path={}", urlencode(&path)));
    }
    if let Some(depth) = depth {
        query.push(format!("depth={depth}"));
    }
    let v = client.get_json(&format!("{base}/files?{}", query.join("&")))?;
    println!("{}", serde_json::to_string_pretty(&v)?);
    Ok(())
}

/// Prints one file of the folder of the job or session at `base`.
fn print_file(
    client: &ClusterClient,
    base: &str,
    path: &str,
    lines: Option<&str>,
    max_bytes: Option<u64>,
) -> anyhow::Result<()> {
    let mut query = vec![format!("path={}", urlencode(path))];
    if let Some(lines) = lines {
        query.push(format!("lines={}", urlencode(lines)));
    }
    if let Some(max_bytes) = max_bytes {
        query.push(format!("max_bytes={max_bytes}"));
    }
    print!(
        "{}",
        client.get_text(&format!("{base}/cat?{}", query.join("&")))?
    );
    Ok(())
}

const START_ARGUMENTS_ANNOTATION: &str = "kubeadp.io/start-arguments";

/// Derive a deterministic DNS-1123 Job object name from an idempotency key.
fn idempotency_job_name(key: &str) -> String {
    let digest = ring::digest::digest(&ring::digest::SHA256, key.as_bytes());
    let mut hex = String::with_capacity(32);
    for byte in &digest.as_ref()[..16] {
        use std::fmt::Write;
        let _ = write!(&mut hex, "{byte:02x}");
    }
    format!("job-idem-{hex}")
}

fn write_canonical_json(out: &mut String, value: &Value) {
    match value {
        Value::Object(map) => {
            let mut entries: Vec<(&String, &Value)> = map.iter().collect();
            entries.sort_by_key(|(k, _)| *k);
            out.push('{');
            for (i, (k, v)) in entries.iter().enumerate() {
                if i > 0 {
                    out.push(',');
                }
                out.push_str(&serde_json::to_string(k).expect("serialize JSON key"));
                out.push(':');
                write_canonical_json(out, v);
            }
            out.push('}');
        }
        Value::Array(items) => {
            out.push('[');
            for (i, v) in items.iter().enumerate() {
                if i > 0 {
                    out.push(',');
                }
                write_canonical_json(out, v);
            }
            out.push(']');
        }
        other => {
            out.push_str(&serde_json::to_string(other).expect("serialize JSON scalar"));
        }
    }
}

/// Compute the SHA-256 hex digest of the canonical `CreateJobRequest` JSON
/// body without `name` and without the `kubeadp.io/start-arguments` annotation.
fn start_arguments_hash(body: &Value) -> String {
    let mut normalized = body.clone();
    if let Some(obj) = normalized.as_object_mut() {
        obj.remove("name");
        let remove_annotations =
            if let Some(ann) = obj.get_mut("annotations").and_then(Value::as_object_mut) {
                ann.remove(START_ARGUMENTS_ANNOTATION);
                ann.is_empty()
            } else {
                false
            };
        if remove_annotations {
            obj.remove("annotations");
        }
    }
    let mut canonical = String::new();
    write_canonical_json(&mut canonical, &normalized);
    let digest = ring::digest::digest(&ring::digest::SHA256, canonical.as_bytes());
    let mut hex = String::with_capacity(64);
    for byte in digest.as_ref() {
        use std::fmt::Write;
        let _ = write!(&mut hex, "{byte:02x}");
    }
    hex
}

fn set_start_arguments_annotation(body: &mut Value, hash: &str) {
    if let Some(obj) = body.as_object_mut() {
        let ann = obj
            .entry("annotations".to_string())
            .or_insert_with(|| json!({}));
        if let Some(map) = ann.as_object_mut() {
            map.insert(START_ARGUMENTS_ANNOTATION.to_string(), json!(hash));
        }
    }
}

fn start_job_with_idempotency(
    client: &ClusterClient,
    ns: &str,
    body: &Value,
    idempotency_key: Option<&str>,
) -> anyhow::Result<Value> {
    let key = idempotency_key.map(str::trim).filter(|k| !k.is_empty());
    let mut req_body = body.clone();
    let expected_hash = key.map(|k| {
        if let Some(obj) = req_body.as_object_mut() {
            let has_name = obj
                .get("name")
                .and_then(Value::as_str)
                .is_some_and(|s| !s.trim().is_empty());
            if !has_name {
                obj.insert("name".to_string(), json!(idempotency_job_name(k)));
            }
        }
        let hash = start_arguments_hash(&req_body);
        set_start_arguments_annotation(&mut req_body, &hash);
        hash
    });

    let post_path = format!("/api/v1/namespaces/{}/jobs", ns);
    match client.post_json(&post_path, Some(&req_body)) {
        Ok(v) => Ok(v),
        Err(err) => {
            let is_conflict = err
                .downcast_ref::<crate::cli::cluster::HttpStatusError>()
                .is_some_and(|e| e.status == 409);
            if let (Some(key), Some(expected_hash), true) = (key, expected_hash, is_conflict) {
                let name = req_body
                    .get("name")
                    .and_then(Value::as_str)
                    .ok_or_else(|| anyhow::anyhow!("missing Job name for idempotency"))?;
                let job_path = format!("/api/v1/namespaces/{}/jobs/{}", ns, urlencode(name));
                let raw_yaml = client.get_text(&format!("{job_path}?output=yaml"))?;
                let existing_obj: Value = serde_yaml_ng::from_str(&raw_yaml).map_err(|e| {
                    anyhow::anyhow!("failed to parse existing job {name:?} YAML: {e}")
                })?;
                let existing_hash = existing_obj
                    .get("metadata")
                    .and_then(|m| m.get("annotations"))
                    .and_then(|a| a.get(START_ARGUMENTS_ANNOTATION))
                    .and_then(Value::as_str);
                if existing_hash == Some(expected_hash.as_str()) {
                    return client.get_json(&job_path);
                }
                anyhow::bail!(
                    "HTTP 409 Conflict: idempotency key {:?} is already used by job {:?} with different arguments",
                    key,
                    name
                );
            }
            Err(err)
        }
    }
}

/// Converts CLI `StartArgs` (resolved against `caller_cwd`) into the kubeadp
/// server's `CreateJobRequest` JSON for `POST /api/v1/namespaces/{ns}/jobs`.
fn operator_start_job_body(
    agent: &str,
    args: &StartArgs,
    repository: Option<&str>,
    caller_cwd: &Path,
) -> anyhow::Result<Value> {
    use anyhow::Context;
    let prompt = resolve_prompt(&args.prompt, caller_cwd)?;
    let mut out = json!({
        "agentRef": { "name": agent },
        "project": args.project,
        "description": prompt,
    });
    let dst = out.as_object_mut().expect("object literal");
    if args.sandbox {
        dst.insert("sandbox".to_string(), json!(true));
    }
    if args.plan {
        dst.insert("plan".to_string(), json!(true));
    }
    if let Some(v) = repository {
        dst.insert("repository".to_string(), json!(v));
    }
    if let Some(v) = &args.git_ref {
        dst.insert("gitRef".to_string(), json!(v));
    }
    if let Some(v) = &args.model {
        dst.insert("model".to_string(), json!(v));
    }
    if let Some(v) = &args.effort {
        dst.insert("effort".to_string(), json!(v));
    }
    if !args.add_dirs.is_empty() {
        dst.insert(
            "addDirs".to_string(),
            json!(args
                .add_dirs
                .iter()
                .map(|p| p.to_string_lossy().to_string())
                .collect::<Vec<_>>()),
        );
    }
    if let Some(v) = &args.print_timeout {
        dst.insert("printTimeout".to_string(), json!(v));
    }
    if let Some(v) = &args.max_runtime {
        dst.insert("maxRuntime".to_string(), json!(v));
    }
    if let Some(v) = &args.proxy {
        dst.insert("proxy".to_string(), json!(v));
    }
    if let Some(v) = &args.from_worktree {
        dst.insert(
            "fromWorktree".to_string(),
            json!(v.to_string_lossy().to_string()),
        );
    }
    if let Some(patch) = &args.from_patch {
        let patch_path = if patch.is_absolute() {
            patch.clone()
        } else {
            caller_cwd.join(patch)
        };
        if !patch_path.exists() {
            anyhow::bail!("Patch file not found: {}", patch_path.display());
        }
        let patch_text = std::fs::read_to_string(&patch_path)
            .with_context(|| format!("Failed to read patch file {}", patch_path.display()))?;
        dst.insert("fromPatch".to_string(), json!({ "text": patch_text }));
    }
    let mut hs = serde_json::Map::new();
    if let Some(v) = &args.hindsight {
        hs.insert(
            "enabled".to_string(),
            json!(matches!(v, crate::core::args::HindsightFlag::On)),
        );
    }
    if let Some(v) = &args.hindsight_query {
        hs.insert("query".to_string(), json!(v));
    }
    if let Some(v) = &args.hindsight_turn_sync {
        hs.insert("turnSync".to_string(), json!(v));
    }
    if !hs.is_empty() {
        dst.insert("hindsight".to_string(), Value::Object(hs));
    }
    if let Some(key) = args
        .idempotency_key
        .as_deref()
        .map(str::trim)
        .filter(|k| !k.is_empty())
    {
        if !out
            .get("name")
            .and_then(Value::as_str)
            .is_some_and(|s| !s.trim().is_empty())
        {
            out.as_object_mut()
                .expect("object literal")
                .insert("name".to_string(), json!(idempotency_job_name(key)));
        }
        let hash = start_arguments_hash(&out);
        set_start_arguments_annotation(&mut out, &hash);
    }
    Ok(out)
}

fn print_completion() {
    let top = "get describe list config auth agent cronjob session team template a2a job completion version";
    let verbs = |names: &[&str]| names.join(" ");

    println!("### bash completion for kubeadp-cli");
    println!("_kubeadp_cli_complete() {{");
    println!("  local cur prev");
    println!("  COMPREPLY=()");
    println!("  cur=\"${{COMP_WORDS[COMP_CWORD]}}\"");
    println!("  prev=\"${{COMP_WORDS[COMP_CWORD-1]}}\"");
    println!("  local top='{}'", top);
    println!("  case \"$prev\" in");
    println!("    get|describe|list) COMPREPLY=( $(compgen -W 'agents jobs templates sessions projects teams cronjobs' -- \"$cur\") ); return 0 ;;");
    println!("    agent) COMPREPLY=( $(compgen -W 'suspend resume quota quota-refresh info models projects gc init repair auth auth-cancel attach' -- \"$cur\") ); return 0 ;;");
    println!("    cronjob) COMPREPLY=( $(compgen -W 'trigger suspend resume' -- \"$cur\") ); return 0 ;;");
    println!("    session) COMPREPLY=( $(compgen -W 'ls get apply delete start stop restart logs message attach share unshare' -- \"$cur\") ); return 0 ;;");
    println!("    team) COMPREPLY=( $(compgen -W 'ls describe' -- \"$cur\") ); return 0 ;;");
    println!("    template) COMPREPLY=( $(compgen -W 'get describe' -- \"$cur\") ); return 0 ;;");
    println!(
        "    job) COMPREPLY=( $(compgen -W '{}' -- \"$cur\") ); return 0 ;;",
        verbs(&[
            "start",
            "list",
            "get",
            "logs",
            "watch",
            "wait",
            "diff",
            "result",
            "files",
            "cat",
            "export",
            "commit",
            "discard",
            "clean",
            "review",
            "message",
            "retry",
            "stop",
            "delete",
            "interrupt",
            "pause",
            "fork",
            "compact",
            "revert",
            "todo",
            "quota-override"
        ])
    );
    println!("    config) COMPREPLY=( $(compgen -W 'context view' -- \"$cur\") ); return 0 ;;");
    println!("    auth) COMPREPLY=( $(compgen -W 'login status token whoami logout' -- \"$cur\") ); return 0 ;;");
    println!("  esac");
    println!("  COMPREPLY=( $(compgen -W \"$top\" -- \"$cur\") )");
    println!("}}");
    println!("complete -F _kubeadp_cli_complete kubeadp-cli");
    println!();
    println!("### zsh completion for kubeadp-cli");
    println!("#compdef kubeadp-cli");
    println!("_kubeadp_cli_top=({})", top);
    println!("_kubeadp_cli() {{");
    println!("  local -a cmds");
    println!("  cmds=({})", top);
    println!("  _describe 'command' cmds");
    println!("}}");
    println!("compdef _kubeadp_cli kubeadp-cli");
}

/// Convert the server's job-log SSE stream into plain lines.
fn strip_sse_to_lines(text: &str, color: &str) -> String {
    let colorize = match color {
        "always" => std::env::var_os("NO_COLOR").is_none(),
        "never" => false,
        _ => std::env::var_os("NO_COLOR").is_none() && atty_is_tty(),
    };
    let mut out = String::new();
    for line in text.lines() {
        let line = line.strip_prefix("data:").map(str::trim).unwrap_or(line);
        if let Ok(v) = serde_json::from_str::<Value>(line) {
            if let Some(content) = v.get("content").and_then(Value::as_str) {
                push_log_line(&mut out, content, colorize);
            } else if let Some(message) = v.get("message").and_then(Value::as_str) {
                push_log_line(&mut out, message, colorize);
            } else if let Some(kind) = v.get("type").and_then(Value::as_str) {
                if kind == "status" {
                    let phase = v.get("phase").and_then(Value::as_str).unwrap_or("unknown");
                    push_log_line(&mut out, &format!("[job status: {}]", phase), false);
                }
            }
        } else if !line.trim().is_empty() {
            push_log_line(&mut out, line, colorize);
        }
    }
    out
}

fn push_log_line(out: &mut String, content: &str, colorize: bool) {
    for l in content.split('\n') {
        if colorize {
            out.push_str(l);
        } else {
            out.push_str(&strip_ansi(l));
        }
        out.push('\n');
    }
}

fn strip_ansi(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    let mut chars = s.chars().peekable();
    while let Some(c) = chars.next() {
        if c == '\u{1b}' && chars.peek() == Some(&'[') {
            chars.next();
            for c2 in chars.by_ref() {
                if c2.is_ascii_alphabetic() {
                    break;
                }
            }
        } else {
            out.push(c);
        }
    }
    out
}

fn atty_is_tty() -> bool {
    use std::io::IsTerminal;
    std::io::stdout().is_terminal()
}

#[derive(Debug, Subcommand)]
pub enum A2aCommand {
    /// List A2A mesh directory principals
    Directory {
        #[arg(short, long, value_enum, default_value_t = OutputFormat::Table)]
        output: OutputFormat,
    },
    /// Manage A2APolicy resources
    Policies {
        #[command(subcommand)]
        command: A2aPoliciesCommand,
    },
    /// View A2A audit log
    Audit {
        /// Maximum number of audit rows to return
        #[arg(long, default_value_t = 100)]
        limit: usize,
        #[arg(short, long, value_enum, default_value_t = OutputFormat::Table)]
        output: OutputFormat,
    },
}

#[derive(Debug, Subcommand)]
pub enum A2aPoliciesCommand {
    /// List A2APolicies in the namespace
    List {
        #[arg(short, long, value_enum, default_value_t = OutputFormat::Table)]
        output: OutputFormat,
    },
    /// Get a single A2APolicy by name
    Get {
        name: String,
        #[arg(short, long, value_enum, default_value_t = OutputFormat::Json)]
        output: OutputFormat,
    },
    /// Delete an A2APolicy by name
    Delete { name: String },
}

fn run_a2a_command(
    client: &ClusterClient,
    namespace: &str,
    command: A2aCommand,
    global_json: bool,
) -> anyhow::Result<()> {
    let eff = |o: OutputFormat| if global_json { OutputFormat::Json } else { o };
    match command {
        A2aCommand::Directory { output } => {
            let path = format!("/api/v1/a2a/v1/directory?namespace={namespace}");
            let val = client.get_json(&path)?;
            println!("{}", render_list_value(&val, "entries", eff(output), None)?);
            Ok(())
        }
        A2aCommand::Policies { command } => match command {
            A2aPoliciesCommand::List { output } => {
                let path = format!("/api/v1/namespaces/{namespace}/a2apolicies");
                let val = client.get_json(&path)?;
                println!("{}", render_list_value(&val, "items", eff(output), None)?);
                Ok(())
            }
            A2aPoliciesCommand::Get { name, output } => {
                let path = format!("/api/v1/namespaces/{namespace}/a2apolicies/{name}");
                let val = client.get_json(&path)?;
                println!("{}", render_item_value(&val, eff(output), None)?);
                Ok(())
            }
            A2aPoliciesCommand::Delete { name } => {
                let path = format!("/api/v1/namespaces/{namespace}/a2apolicies/{name}");
                let v = client.delete_json(&path)?;
                println!("{}", format_a2a_policy_deleted(&name, &v, global_json)?);
                Ok(())
            }
        },
        A2aCommand::Audit { limit, output } => {
            let output = eff(output);
            let path = format!("/api/v1/a2a/v1/audit?namespace={namespace}&limit={limit}");
            let val = client.get_json(&path)?;
            let total = val.get("total").and_then(|v| v.as_u64()).unwrap_or(0);
            if total == 0 && matches!(output, OutputFormat::Table) {
                println!("Audit is off (no A2A audit events recorded).");
                return Ok(());
            }
            println!("{}", render_list_value(&val, "rows", output, None)?);
            Ok(())
        }
    }
}

fn build_session_share_body(
    expires_in: Option<&str>,
    allowed_ips: &[String],
    allow_typing: bool,
) -> Value {
    let mut obj = serde_json::Map::new();
    obj.insert("enabled".to_string(), Value::Bool(true));
    obj.insert("readOnly".to_string(), Value::Bool(!allow_typing));
    if let Some(exp) = expires_in {
        obj.insert("expiresIn".to_string(), Value::String(exp.to_string()));
    }
    if !allowed_ips.is_empty() {
        obj.insert(
            "allowedIPs".to_string(),
            Value::Array(
                allowed_ips
                    .iter()
                    .map(|ip| Value::String(ip.clone()))
                    .collect(),
            ),
        );
    }
    Value::Object(obj)
}

/// Render one JSON event line of a session's persisted event log as a readable
/// row, so `kubeadp-cli session logs` shows a concise line per event instead of
/// the raw JSON object. Lines that do not parse as a event object are returned
/// unchanged.
fn render_session_log_line(line: &str) -> String {
    let trimmed = line.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    let Ok(Value::Object(obj)) = serde_json::from_str::<Value>(trimmed) else {
        return trimmed.to_string();
    };
    let time = obj.get("time").and_then(Value::as_str).unwrap_or("");
    let event = obj.get("event").and_then(Value::as_str).unwrap_or("");
    let session = obj.get("session").and_then(Value::as_str).unwrap_or("");
    let message = obj.get("message").and_then(Value::as_str).unwrap_or("");

    let mut out = format!("[{time}] ");
    if !event.is_empty() {
        out.push_str(event);
        out.push(' ');
    }
    if !session.is_empty() {
        out.push_str(session);
        out.push(' ');
    }
    out.push_str(message);

    let mut extras: Vec<(&String, &Value)> = obj
        .iter()
        .filter(|(k, v)| {
            !v.is_null()
                && !matches!(
                    k.as_str(),
                    "time" | "level" | "component" | "event" | "session" | "message"
                )
        })
        .collect();
    extras.sort_by(|a, b| a.0.cmp(b.0));
    for (k, v) in extras {
        out.push(' ');
        out.push_str(k);
        out.push('=');
        out.push_str(&session_log_value_plain(v));
    }
    out
}

/// Render a JSON event extra value as plain text (a string without quotes).
fn session_log_value_plain(v: &Value) -> String {
    match v {
        Value::String(s) => s.clone(),
        other => other.to_string(),
    }
}

fn format_session_share_text(server: &str, v: &Value) -> String {
    let base = server.trim_end_matches('/');
    let link = v
        .get("path")
        .and_then(|p| p.as_str())
        .map(|p| format!("{base}{p}"))
        .unwrap_or_else(|| "(provisioning)".to_string());
    let enabled = v.get("enabled").and_then(|b| b.as_bool()).unwrap_or(false);
    let active = v.get("active").and_then(|b| b.as_bool()).unwrap_or(false);
    let state = if !enabled {
        "disabled"
    } else if active {
        "active"
    } else {
        "provisioning"
    };
    let mode = if v.get("readOnly").and_then(|b| b.as_bool()).unwrap_or(true) {
        "read-only"
    } else {
        "read-write"
    };
    let expiry = v
        .get("expiresAt")
        .and_then(|e| e.as_str())
        .unwrap_or("none");
    let mut lines = vec![
        format!("Link: {link}"),
        format!("State: {state}"),
        format!("Mode: {mode}"),
        format!("Expiry: {expiry}"),
    ];
    if let Some(ips) = v.get("allowedIPs").and_then(|a| a.as_array()) {
        if !ips.is_empty() {
            let joined: Vec<&str> = ips.iter().filter_map(|i| i.as_str()).collect();
            lines.push(format!("Allowed IPs: {}", joined.join(", ")));
        }
    }
    lines.join("\n")
}

#[cfg(test)]
mod tests {
    use super::*;
    use clap::CommandFactory;

    #[test]
    fn help_renders_server_only_submenus() {
        let mut cmd = KubeadpCli::command();
        let help = cmd.render_help().to_string();
        assert!(help.contains("job"));
        assert!(help.contains("agent"));
        assert!(!help.contains("--remote"));
    }

    #[test]
    fn rejects_legacy_remote_flag() {
        let err = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "--remote",
            "http://127.0.0.1:4096",
            "job",
            "list",
        ]);
        assert!(err.is_err(), "--remote must not be accepted");
    }

    #[test]
    fn parses_agent_subcommands() {
        for argv in [
            vec!["kubeadp-cli", "agent", "quota", "ag-1"],
            vec!["kubeadp-cli", "agent", "models", "ag-1"],
            vec!["kubeadp-cli", "agent", "info", "ag-1"],
            vec!["kubeadp-cli", "agent", "projects", "ag-1"],
            vec!["kubeadp-cli", "agent", "gc", "ag-1", "--dry-run"],
            vec!["kubeadp-cli", "agent", "auth-cancel", "ag-1"],
        ] {
            KubeadpCli::try_parse_from(argv).expect("parse agent subcommand");
        }
    }

    #[test]
    fn parses_job_server_commands() {
        for argv in [
            vec![
                "kubeadp-cli",
                "--agent",
                "w",
                "job",
                "start",
                "proj",
                "prompt",
                "--model",
                "m1",
                "--wait",
                "--dry-run",
                "-o",
                "name",
            ],
            vec!["kubeadp-cli", "job", "list", "-o", "json"],
            vec!["kubeadp-cli", "job", "get", "j-1", "-o", "yaml"],
            vec![
                "kubeadp-cli",
                "job",
                "logs",
                "j-1",
                "--follow",
                "--timeout",
                "30s",
            ],
            vec!["kubeadp-cli", "job", "watch", "j-1", "--timeout", "30s"],
            vec!["kubeadp-cli", "job", "wait", "j-1", "--timeout", "30s"],
            vec!["kubeadp-cli", "job", "stop", "j-1"],
            vec!["kubeadp-cli", "job", "delete", "j-1"],
        ] {
            KubeadpCli::try_parse_from(argv).expect("parse job subcommand");
        }
    }

    #[test]
    fn terminal_exit_codes_match_docs() {
        assert_eq!(terminal_exit_code("Completed"), Some(0));
        assert_eq!(terminal_exit_code("Failed"), Some(2));
        assert_eq!(terminal_exit_code("Stopped"), Some(2));
        assert_eq!(terminal_exit_code("Running"), None);
        assert_eq!(terminal_exit_code("Queued"), None);
    }

    #[test]
    fn strips_sse_job_log_events_and_ansi() {
        let sse = "data: {\"type\":\"status\",\"phase\":\"Running\"}\n\
                   data: {\"type\":\"log\",\"content\":\"line one\\u001b[31mred\\u001b[0m\\n\"}\n\
                   data: {\"type\":\"error\",\"message\":\"boom\"}\n";
        let out = strip_sse_to_lines(sse, "never");
        assert!(out.contains("line onered"));
        assert!(out.contains("boom"));
        assert!(out.contains("job status: Running"));
        assert!(!out.contains("\u{1b}"));
    }

    /// The names are those of the retry route; it refuses any other.
    #[test]
    fn retry_body_carries_every_option() {
        let args = RetryArgs {
            model: Some("m".to_string()),
            job_id: "j".to_string(),
            hindsight: Some(crate::core::args::HindsightFlag::Off),
            hindsight_query: Some("q".to_string()),
            hindsight_turn_sync: Some(true),
            compact_before_retry: Some(crate::core::args::CompactFlag::Off),
            prompt: Some("go on".to_string()),
            credentials: None,
        };
        assert_eq!(
            retry_body(&args, Path::new("/")).unwrap(),
            json!({
                "prompt": "go on",
                "model": "m",
                "hindsight": "off",
                "hindsight_query": "q",
                "hindsight_turn_sync": true,
                "compact": false,
            })
        );
    }

    #[test]
    fn operator_start_job_body_maps_to_create_job_request() {
        let parsed = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "--agent",
            "worker-a",
            "job",
            "start",
            "my-proj",
            "do the task",
            "--repository",
            "web",
            "--ref",
            "main",
            "--plan",
            "--model",
            "m1",
        ])
        .unwrap();
        let TopCommand::Job { command } = parsed.command else {
            panic!("expected Job command");
        };
        let JobCommand::Start(args) = *command else {
            panic!("expected JobCommand::Start");
        };
        let body = operator_start_job_body(
            "worker-a",
            &args.start,
            args.repository.as_deref(),
            Path::new("."),
        )
        .unwrap();
        assert_eq!(body["agentRef"]["name"], "worker-a");
        assert_eq!(body["project"], "my-proj");
        assert_eq!(body["repository"], "web");
        assert_eq!(body["description"], "do the task");
        assert_eq!(body["gitRef"], "main");
        assert_eq!(body["plan"], true);
        assert_eq!(body["model"], "m1");
        assert!(body.get("sandbox").is_none());
    }

    #[test]
    fn ca_bundle_only_used_when_server_comes_from_context() {
        let _guard = crate::test_env_lock();
        let tmp = tempfile::tempdir().unwrap();
        let cfg_path = tmp.path().join("config.toml");
        std::fs::write(
            &cfg_path,
            "current_context = \"prod\"\n\n[contexts.prod]\nserver = \"https://ctx.example.com\"\nnamespace = \"default\"\nca_bundle = \"/path/to/bundle.pem\"\n",
        )
        .unwrap();
        std::env::set_var("KUBEADP_CLI_CONFIG", cfg_path.as_os_str());
        let (server, _ns, ca_bundle) = resolve_cluster_target(None, None).expect("no server flag");
        assert_eq!(server, "https://ctx.example.com");
        assert_eq!(ca_bundle.as_deref(), Some("/path/to/bundle.pem"));

        let (server, _ns, ca_bundle) =
            resolve_cluster_target(Some("https://other.example.com"), None).expect("server flag");
        std::env::remove_var("KUBEADP_CLI_CONFIG");
        assert_eq!(server, "https://other.example.com");
        assert_eq!(ca_bundle, None);
    }

    #[test]
    fn parses_session_share_and_unshare() {
        let cli = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "session",
            "share",
            "sess-a",
            "--expires-in",
            "24h",
            "--allowed-ip",
            "10.0.0.0/8",
            "--allow-typing",
            "-o",
            "json",
        ])
        .unwrap();
        match cli.command {
            TopCommand::Session {
                command:
                    SessionCommand::Share {
                        name,
                        expires_in,
                        allowed_ips,
                        allow_typing,
                        output,
                    },
            } => {
                assert_eq!(name, "sess-a");
                assert_eq!(expires_in.as_deref(), Some("24h"));
                assert_eq!(allowed_ips, vec!["10.0.0.0/8"]);
                assert!(allow_typing);
                assert_eq!(output, "json");
            }
            other => panic!("unexpected command: {other:?}"),
        }
    }

    #[test]
    fn auth_login_verifies_with_server_and_never_stores_token() {
        use std::io::Read;
        use std::net::TcpListener;

        fn spawn_info_server(status: &str, body: &str) -> (String, std::thread::JoinHandle<()>) {
            let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
            let addr = listener.local_addr().expect("local_addr");
            let status = status.to_string();
            let body = body.to_string();
            let handle = std::thread::spawn(move || {
                if let Ok((mut stream, _)) = listener.accept() {
                    let mut buf = [0u8; 1024];
                    let _ = stream.read(&mut buf);
                    let resp = format!(
                        "HTTP/1.1 {status}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes());
                }
            });
            (format!("http://{addr}"), handle)
        }

        let dir = std::env::temp_dir().join(format!("kubeadp-login-test-{}", std::process::id()));
        let path = dir.join("config.toml");
        let _ = std::fs::remove_dir_all(&dir);

        let oidc_err = login_and_save_context(
            &path,
            "http://127.0.0.1:1",
            Some("oidc-ctx"),
            "agents",
            None,
            "oidc",
            LoginToken::default(),
        )
        .unwrap_err();
        assert!(oidc_err.to_string().contains("OIDC"));
        assert!(!path.exists());

        let (url_401, h_401) = spawn_info_server("401 Unauthorized", r#"{"error":"unauthorized"}"#);
        let err_401 = login_and_save_context(
            &path,
            &url_401,
            Some("bad"),
            "agents",
            None,
            "token",
            LoginToken {
                value: Some("bad-tok".into()),
                file: None,
            },
        )
        .unwrap_err();
        h_401.join().unwrap();
        assert!(err_401.to_string().contains("401"));
        assert!(!path.exists());

        let (url_ok, h_ok) = spawn_info_server(
            "200 OK",
            r#"{"version":"v1","auth":{"mode":"token","user":"alice"}}"#,
        );
        let secret_tok = "super-secret-bearer-token";
        let (name, user, mode) = login_and_save_context(
            &path,
            &url_ok,
            Some("prod"),
            "agents",
            None,
            "token",
            LoginToken {
                value: Some(secret_tok.into()),
                file: Some(Path::new("/tmp/kubeadp-token")),
            },
        )
        .expect("login succeeds on 200");
        h_ok.join().unwrap();
        assert_eq!(name, "prod");
        assert_eq!(user, "alice");
        assert_eq!(mode, "token");

        let raw = std::fs::read_to_string(&path).expect("read config");
        assert!(!raw.contains(secret_tok));
        assert!(raw.contains("/tmp/kubeadp-token"));
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn job_terminal_exit_code_handles_all_terminal_states() {
        // completed -> 0
        assert_eq!(
            job_terminal_exit_code(
                &json!({ "phase": "Completed", "worker": { "status": "done" } })
            ),
            Some(0)
        );
        // failed -> 2
        assert_eq!(
            job_terminal_exit_code(&json!({ "phase": "Failed", "worker": { "status": "failed" } })),
            Some(2)
        );
        // stopped (Completed + Stopped/UserStopped) -> 2
        assert_eq!(
            job_terminal_exit_code(&json!({
                "phase": "Completed",
                "conditions": [{ "type": "Stopped", "status": "True", "reason": "UserStopped" }]
            })),
            Some(2)
        );
        // timeout (Completed + Stopped/Timeout) -> 2
        assert_eq!(
            job_terminal_exit_code(&json!({
                "phase": "Completed",
                "conditions": [{ "type": "Stopped", "status": "True", "reason": "Timeout" }]
            })),
            Some(2)
        );
        // quota-exhausted -> 2
        assert_eq!(
            job_terminal_exit_code(&json!({
                "phase": "Failed",
                "worker": { "status": "quota-exhausted" }
            })),
            Some(2)
        );
        // lost -> 2
        assert_eq!(
            job_terminal_exit_code(&json!({
                "phase": "Completed",
                "worker": { "status": "lost" }
            })),
            Some(2)
        );
        // a failed attempt of a Job that is retried has not ended -> None
        assert_eq!(
            job_terminal_exit_code(
                &json!({ "phase": "Running", "worker": { "status": "failed" } })
            ),
            None
        );
        // running -> None
        assert_eq!(
            job_terminal_exit_code(
                &json!({ "phase": "Running", "worker": { "status": "running" } })
            ),
            None
        );
    }

    #[test]
    fn stream_job_logs_times_out_on_silent_server() {
        use std::io::Read;
        use std::net::TcpListener;

        let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
        let addr = listener.local_addr().expect("addr");
        let handle = std::thread::spawn(move || {
            for stream in listener.incoming().take(3).flatten() {
                let mut stream = stream;
                let mut buf = [0u8; 1024];
                let _ = stream.read(&mut buf);
                let req = String::from_utf8_lossy(&buf);
                if req.contains("/logs?") {
                    // Send SSE headers and stay silent until client disconnects.
                    let _ = stream
                        .write_all(b"HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n");
                    let _ = stream.flush();
                    thread::sleep(Duration::from_secs(3));
                } else {
                    let body = r#"{"phase":"Running","worker":{"status":"running"}}"#;
                    let resp = format!(
                        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes());
                }
            }
        });

        let client = ClusterClient::new(format!("http://{addr}"), None, None).unwrap();
        let start = Instant::now();
        let code = stream_job_logs(
            &client,
            "default",
            "quiet-job",
            "never",
            Some(Instant::now() + Duration::from_secs(1)),
        )
        .expect("silent stream should return timeout code");
        assert_eq!(code, 3);
        assert!(start.elapsed() < Duration::from_secs(5));
        drop(handle);
    }

    #[test]
    fn stream_job_logs_reconnects_after_eof_while_running_until_terminal() {
        use std::io::Read;
        use std::net::TcpListener;
        use std::sync::atomic::{AtomicUsize, Ordering};
        use std::sync::Arc;

        let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
        let addr = listener.local_addr().expect("addr");
        let status_calls = Arc::new(AtomicUsize::new(0));
        let log_calls = Arc::new(AtomicUsize::new(0));
        let sc = status_calls.clone();
        let lc = log_calls.clone();

        let handle = std::thread::spawn(move || {
            for stream in listener.incoming().flatten() {
                let mut stream = stream;
                let mut buf = [0u8; 1024];
                let _ = stream.read(&mut buf);
                let req = String::from_utf8_lossy(&buf);
                if req.contains("/logs?") {
                    let n = lc.fetch_add(1, Ordering::SeqCst);
                    let body = if n == 0 {
                        "data: {\"type\":\"log\",\"content\":\"line 1\\n\"}\n\n"
                    } else {
                        "data: {\"type\":\"log\",\"content\":\"line 1\\n\"}\n\ndata: {\"type\":\"log\",\"content\":\"line 2\\n\"}\n\n"
                    };
                    let resp = format!(
                        "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes());
                } else {
                    let n = sc.fetch_add(1, Ordering::SeqCst);
                    let body = if n == 0 {
                        r#"{"phase":"Running","worker":{"status":"running"}}"#
                    } else {
                        r#"{"phase":"Completed","conditions":[{"type":"Stopped","status":"True","reason":"Timeout"}]}"#
                    };
                    let resp = format!(
                        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes());
                    if n >= 1 {
                        break;
                    }
                }
            }
        });

        let client = ClusterClient::new(format!("http://{addr}"), None, None).unwrap();
        let code = stream_job_logs(
            &client,
            "default",
            "flaky-job",
            "never",
            Some(Instant::now() + Duration::from_secs(5)),
        )
        .expect("reconnect should succeed");
        assert_eq!(code, 2, "Completed + Stopped/Timeout must exit 2");
        assert!(
            log_calls.load(Ordering::SeqCst) >= 2,
            "must reconnect after EOF"
        );
        drop(handle);
    }

    #[test]
    fn stream_job_logs_keeps_one_connection_across_silence_and_midline_split() {
        use std::io::Read;
        use std::net::TcpListener;
        use std::sync::atomic::{AtomicUsize, Ordering};
        use std::sync::Arc;

        // The server stays silent for 3s, then sends one line split into two
        // halves with a pause in between, and keeps the connection open. The
        // client must consume it all on a single connection - a read timeout
        // (1s here) must never reopen the stream or lose the partial line.
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
        let addr = listener.local_addr().expect("addr");
        let log_conns = Arc::new(AtomicUsize::new(0));
        let lc = log_conns.clone();

        let handle = std::thread::spawn(move || {
            let mut status_calls = 0;
            for stream in listener.incoming().flatten() {
                let mut stream = stream;
                let mut buf = [0u8; 1024];
                let _ = stream.read(&mut buf);
                let req = String::from_utf8_lossy(&buf);
                if req.contains("/logs?") {
                    lc.fetch_add(1, Ordering::SeqCst);
                    let mut s = stream;
                    std::thread::spawn(move || {
                        let _ = s.write_all(
                            b"HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n",
                        );
                        let _ = s.flush();
                        thread::sleep(Duration::from_secs(3));
                        // First half of the line (no newline yet).
                        let _ = s.write_all(b"data: {\"type\":\"log\",\"content\":\"hello ");
                        let _ = s.flush();
                        thread::sleep(Duration::from_millis(400));
                        // Second half completes the line; then a blank SSE line.
                        let _ = s.write_all(b"world\\n\"}\n\n");
                        let _ = s.flush();
                        // Hold the connection open so the terminal state is
                        // observed only via the periodic status check.
                        thread::sleep(Duration::from_secs(30));
                    });
                } else {
                    status_calls += 1;
                    let body = r#"{"phase":"Completed"}"#;
                    let resp = format!(
                        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes());
                    if status_calls >= 3 {
                        break;
                    }
                }
            }
        });

        let client = ClusterClient::new(format!("http://{addr}"), None, None).unwrap();
        let code = stream_job_logs(
            &client,
            "default",
            "split-line-job",
            "never",
            Some(Instant::now() + Duration::from_secs(30)),
        )
        .expect("one-connection stream should complete");
        assert_eq!(code, 0, "Completed must exit 0");
        assert_eq!(
            log_conns.load(Ordering::SeqCst),
            1,
            "a silent stream split mid-line must not reopen the connection"
        );
        drop(handle);
    }

    #[test]
    fn wait_for_jobs_retries_transient_errors_and_stops_on_permanent() {
        use std::io::Read;
        use std::net::TcpListener;
        use std::sync::atomic::{AtomicUsize, Ordering};
        use std::sync::Arc;

        // 1. Transient errors (429, 502, 503, 504) keep polling until Completed -> 0.
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
        let addr = listener.local_addr().expect("addr");
        let calls = Arc::new(AtomicUsize::new(0));
        let c = calls.clone();
        let h1 = std::thread::spawn(move || {
            for stream in listener.incoming().take(5).flatten() {
                let mut stream = stream;
                let mut buf = [0u8; 1024];
                let _ = stream.read(&mut buf);
                let n = c.fetch_add(1, Ordering::SeqCst);
                let (status, body) = match n {
                    0 => ("429 Too Many Requests", "rate limited"),
                    1 => ("502 Bad Gateway", "bad gateway"),
                    2 => ("503 Service Unavailable", "unavailable"),
                    3 => ("504 Gateway Timeout", "timeout"),
                    _ => (
                        "200 OK",
                        r#"{"phase":"Completed","worker":{"status":"done"}}"#,
                    ),
                };
                let resp = format!(
                    "HTTP/1.1 {status}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                    body.len()
                );
                let _ = stream.write_all(resp.as_bytes());
            }
        });
        let client = ClusterClient::new(format!("http://{addr}"), None, None).unwrap();
        let code = wait_for_jobs_with_baseline(
            &client,
            "default",
            &["j-transient".to_string()],
            false,
            Some("5s"),
            None,
            Duration::from_millis(10),
        )
        .expect("transient errors should retry");
        assert_eq!(code, 0);
        assert_eq!(calls.load(Ordering::SeqCst), 5);
        let _ = h1.join();

        // 2. Permanent errors (401, 403, 404) abort immediately.
        for permanent_status in ["401 Unauthorized", "403 Forbidden", "404 Not Found"] {
            let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
            let addr = listener.local_addr().expect("addr");
            let status_s = permanent_status.to_string();
            let h = std::thread::spawn(move || {
                if let Ok((mut stream, _)) = listener.accept() {
                    let mut buf = [0u8; 1024];
                    let _ = stream.read(&mut buf);
                    let body = "denied";
                    let resp = format!(
                        "HTTP/1.1 {status_s}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes());
                }
            });
            let client = ClusterClient::new(format!("http://{addr}"), None, None).unwrap();
            let err = wait_for_jobs_with_baseline(
                &client,
                "default",
                &["j-perm".to_string()],
                false,
                Some("5s"),
                None,
                Duration::from_millis(10),
            )
            .expect_err("permanent error must abort immediately");
            assert!(err.to_string().contains(&permanent_status[..3]));
            let _ = h.join();
        }
    }

    #[test]
    fn wait_after_retry_ignores_stale_completion() {
        let mut baselines = std::collections::HashMap::new();
        baselines.insert(
            "j-1".to_string(),
            JobWaitBaseline {
                finished_at: Some("2026-12-25T00:00:00Z".to_string()),
                retry_count: Some(1),
            },
        );
        let bl = baselines.get("j-1").unwrap();
        // Same retry_count and finishedAt -> stale.
        assert!(is_stale_after_retry(
            &json!({
                "phase": "Completed",
                "worker": { "status": "done", "retryCount": 1, "finishedAt": "2026-12-25T00:00:00Z" }
            }),
            bl
        ));
        // Higher retry_count and new finishedAt -> fresh terminal state.
        assert!(!is_stale_after_retry(
            &json!({
                "phase": "Completed",
                "worker": { "status": "done", "retryCount": 2, "finishedAt": "2026-12-25T00:01:00Z" }
            }),
            bl
        ));
    }

    #[test]
    fn cli_reference_md_matches_clap_commands() {
        let doc_path = Path::new(env!("CARGO_MANIFEST_DIR")).join("docs/cli-reference.md");
        let doc =
            std::fs::read_to_string(&doc_path).expect("docs/cli-reference.md must be readable");
        let cmd = KubeadpCli::command();
        for top in cmd.get_subcommands() {
            let top_name = top.get_name();
            if top_name == "help" {
                continue;
            }
            assert!(
                doc.contains(&format!("`{top_name}`"))
                    || doc.contains(&format!("kubeadp-cli {top_name}")),
                "docs/cli-reference.md missing top-level command `{top_name}`"
            );
            for sub in top.get_subcommands() {
                let sub_name = sub.get_name();
                if sub_name == "help" {
                    continue;
                }
                let needle = format!("{top_name} {sub_name}");
                assert!(
                    doc.contains(&needle),
                    "docs/cli-reference.md missing subcommand `{needle}`"
                );
            }
        }
    }

    /// The (group, subcommand) pairs the binary really offers, from the clap
    /// tree. A message that names a real group may only follow it with a
    /// subcommand that group actually has.
    fn cli_ref_allowed() -> std::collections::HashMap<String, std::collections::HashSet<String>> {
        let mut allowed = std::collections::HashMap::new();
        for top in KubeadpCli::command().get_subcommands() {
            let top_name = top.get_name().to_string();
            if top_name == "help" {
                continue;
            }
            let subs: std::collections::HashSet<String> = top
                .get_subcommands()
                .map(|sub| sub.get_name().to_string())
                .filter(|name| name != "help")
                .collect();
            allowed.insert(top_name, subs);
        }
        allowed
    }

    fn is_cli_word(token: &str) -> bool {
        let mut chars = token.chars();
        match chars.next() {
            Some(c) if c.is_ascii_lowercase() => {}
            _ => return false,
        }
        chars.all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '-')
    }

    /// The `kubeadp-cli <group> <command>` references a text makes that the
    /// clap tree does not offer. Only real groups are checked, so prose that
    /// merely mentions the binary is never a violation.
    fn cli_ref_violations(
        text: &str,
        allowed: &std::collections::HashMap<String, std::collections::HashSet<String>>,
    ) -> Vec<String> {
        let mut violations = Vec::new();
        for line in text.lines() {
            let mut from = 0usize;
            while let Some(rel) = line[from..].find("kubeadp-cli") {
                let at = from + rel;
                let bounded = line[..at]
                    .chars()
                    .next_back()
                    .is_none_or(|c| !c.is_alphanumeric() && c != '-' && c != '_');
                if bounded {
                    let tokens: Vec<&str> = line[at + "kubeadp-cli".len()..]
                        .split_whitespace()
                        .take(2)
                        .collect();
                    if tokens.len() == 2 && is_cli_word(tokens[0]) && is_cli_word(tokens[1]) {
                        if let Some(subs) = allowed.get(tokens[0]) {
                            if !subs.contains(tokens[1]) {
                                violations.push(format!("kubeadp-cli {} {}", tokens[0], tokens[1]));
                            }
                        }
                    }
                }
                from = at + "kubeadp-cli".len();
            }
        }
        violations
    }

    /// Every `kubeadp-cli <group> <command>` reference in the repository's
    /// Rust and Go sources, checked against the clap tree.
    fn walk_repo_cli_refs(
        root: &std::path::Path,
        allowed: &std::collections::HashMap<String, std::collections::HashSet<String>>,
    ) -> Vec<String> {
        let mut bad = Vec::new();
        let mut stack = vec![root.to_path_buf()];
        while let Some(dir) = stack.pop() {
            let Ok(entries) = std::fs::read_dir(&dir) else {
                continue;
            };
            for entry in entries.flatten() {
                let path = entry.path();
                let name = entry.file_name().to_string_lossy().to_string();
                if path.is_dir() {
                    let skip = matches!(
                        name.as_str(),
                        "target" | "vendor" | "node_modules" | ".git" | ".worktree"
                    );
                    if !skip {
                        stack.push(path);
                    }
                    continue;
                }
                let is_source = matches!(
                    path.extension().and_then(|e| e.to_str()),
                    Some("rs") | Some("go")
                );
                if !is_source {
                    continue;
                }
                let Ok(text) = std::fs::read_to_string(&path) else {
                    continue;
                };
                let rel = path.strip_prefix(root).unwrap_or(&path);
                for (i, line) in text.lines().enumerate() {
                    for pair in cli_ref_violations(line, allowed) {
                        bad.push(format!("{}:{}: {}", rel.display(), i + 1, pair));
                    }
                }
            }
        }
        bad
    }

    /// Help and error messages may only name commands the CLI really has: a
    /// real group followed by one of its real subcommands.
    #[test]
    fn cli_references_name_only_real_commands() {
        let allowed = cli_ref_allowed();

        // The detector flags a real group followed by a subcommand it does
        // not have, and accepts a real pair. The fake name is built at run
        // time so this file does not carry a violation itself.
        assert!(
            !cli_ref_violations(
                &format!("stop it with kubeadp-cli job {}", "tail x"),
                &allowed
            )
            .is_empty(),
            "a reference to a removed command must be flagged"
        );
        assert!(
            cli_ref_violations(
                &format!("stop it with kubeadp-cli job {}", "stop x"),
                &allowed
            )
            .is_empty(),
            "a reference to a real command must not be flagged"
        );
        // Prose that is not a command reference is not checked.
        assert!(cli_ref_violations("the kubeadp-cli and the bundled engines", &allowed).is_empty());

        let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("..")
            .join("..")
            .canonicalize()
            .expect("repo root");
        let bad = walk_repo_cli_refs(&root, &allowed);
        assert!(
            bad.is_empty(),
            "messages must only name real kubeadp-cli commands:\n{}",
            bad.join("\n")
        );
    }

    fn collect_leaf_commands(cmd: &clap::Command, prefix: &str, out: &mut Vec<String>) {
        let subs: Vec<&clap::Command> = cmd
            .get_subcommands()
            .filter(|s| s.get_name() != "help")
            .collect();
        if subs.is_empty() {
            if !prefix.is_empty() {
                out.push(prefix.to_string());
            }
            return;
        }
        for sub in subs {
            let next = if prefix.is_empty() {
                sub.get_name().to_string()
            } else {
                format!("{prefix} {}", sub.get_name())
            };
            collect_leaf_commands(sub, &next, out);
        }
    }

    /// Every leaf command in the CLI must declare how it handles `--json`, and
    /// every command with its own formatter is verified to emit valid JSON.
    #[test]
    fn every_command_supports_json_output() {
        let mut leaves = Vec::new();
        collect_leaf_commands(&KubeadpCli::command(), "", &mut leaves);

        // Commands that either stream raw content, open an interactive
        // terminal, print shell completions, or produce no stdout.
        let raw_or_interactive = [
            "agent attach",
            "completion",
            "job cat",
            "job diff",
            "job logs",
            "job wait",
            "session attach",
            "session cat",
        ];

        // Commands that always serialize JSON or delegate to eff_output /
        // global_json in execute().
        let always_json_or_eff_output = [
            "a2a audit",
            "a2a directory",
            "a2a policies get",
            "a2a policies list",
            "agent auth",
            "agent auth-cancel",
            "agent gc",
            "agent info",
            "agent init",
            "agent models",
            "agent projects",
            "agent quota",
            "agent quota-refresh",
            "agent repair",
            "agent resume",
            "agent suspend",
            "cronjob resume",
            "cronjob suspend",
            "cronjob trigger",
            "describe",
            "get",
            "job clean",
            "job commit",
            "job compact",
            "job delete",
            "job discard",
            "job files",
            "job fork",
            "job get",
            "job interrupt",
            "job list",
            "job message",
            "job pause",
            "job quota-override",
            "job result",
            "job retry",
            "job revert",
            "job review",
            "job start",
            "job stop",
            "job todo",
            "job watch",
            "list",
            "session delete",
            "session files",
            "session get",
            "session ls",
            "session message",
            "session restart",
            "session share",
            "session start",
            "session stop",
            "session unshare",
            "team describe",
            "team ls",
            "template describe",
            "template get",
        ];

        let cfg = CliConfig::default();
        let mut formatted: Vec<(&str, String)> = vec![
            (
                "config view",
                format_config_view(&cfg, true).expect("config view json"),
            ),
            (
                "config context list",
                format_context_list(&cfg, true).expect("context list json"),
            ),
            (
                "config context use",
                format_json_or_text(
                    &json!({ "current_context": "dev" }),
                    "Switched to context \"dev\".".to_string(),
                    true,
                )
                .expect("context use json"),
            ),
            (
                "config context add",
                format_json_or_text(
                    &json!({ "name": "dev", "server": "https://s", "namespace": "default", "auth_method": "token", "current": true }),
                    "Context \"dev\" saved.".to_string(),
                    true,
                )
                .expect("context add json"),
            ),
            (
                "config context delete",
                format_json_or_text(
                    &json!({ "deleted": "dev", "current_context": Value::Null }),
                    "Context \"dev\" deleted.".to_string(),
                    true,
                )
                .expect("context delete json"),
            ),
            (
                "auth login",
                format_auth_login("https://s", "alice", "token", "dev", "default", false, true)
                    .expect("auth login json"),
            ),
            (
                "auth whoami",
                format_auth_whoami("alice", "token", "https://s", "default", true)
                    .expect("auth whoami json"),
            ),
            (
                "auth logout",
                format_auth_logout(Some("dev"), true).expect("auth logout json"),
            ),
            (
                "auth status",
                format_auth_status(None, true).expect("auth status json"),
            ),
            (
                "auth token",
                format_auth_status(None, true).expect("auth token json"),
            ),
            (
                "session apply",
                format_session_apply(&json!({ "name": "s1" }), "s1", "a1", true)
                    .expect("session apply json"),
            ),
            (
                "session logs",
                format_session_log_line("hello log line", true).expect("session logs json"),
            ),
            (
                "a2a policies delete",
                format_a2a_policy_deleted("p1", &json!({ "deleted": true }), true)
                    .expect("a2a policies delete json"),
            ),
            (
                "job export",
                format_job_export_out("out.patch", 42, true).expect("job export json"),
            ),
            ("version", format_version("1.0.0", true).expect("version json")),
        ];

        for (name, out) in &formatted {
            let parsed: Result<Value, _> = serde_json::from_str(out);
            assert!(
                parsed.is_ok(),
                "command `{name}` with --json did not emit valid JSON: {out:?}"
            );
        }

        let formatted_names: Vec<&str> = formatted.drain(..).map(|(n, _)| n).collect();
        let mut missing = Vec::new();
        for leaf in &leaves {
            let s = leaf.as_str();
            if !raw_or_interactive.contains(&s)
                && !always_json_or_eff_output.contains(&s)
                && !formatted_names.contains(&s)
            {
                missing.push(s);
            }
        }
        assert!(
            missing.is_empty(),
            "new or unclassified commands missing --json coverage: {missing:?}"
        );
    }

    #[test]
    fn context_add_refuses_token_flag_without_leaking_value() {
        let secret = "super-secret-inline-token-xyz";
        let argv = [
            "kubeadp-cli",
            "config",
            "context",
            "add",
            "dev",
            "--server",
            "https://example.test",
            "--token",
            secret,
        ];
        assert!(args_include_token_flag(
            argv.iter().map(std::ffi::OsString::from)
        ));
        assert!(args_include_token_flag(
            ["kubeadp-cli", "--token=abc", "config", "context", "add"]
                .iter()
                .map(std::ffi::OsString::from)
        ));
        assert!(!args_include_token_flag(
            [
                "kubeadp-cli",
                "config",
                "context",
                "add",
                "dev",
                "--server",
                "https://example.test"
            ]
            .iter()
            .map(std::ffi::OsString::from)
        ));

        let err = reject_context_add_token(true).expect_err("must refuse --token");
        let msg = err.to_string();
        assert!(msg.contains("does not store bearer tokens"));
        assert!(msg.contains("token-file"));
        assert!(!msg.contains(secret));
        assert!(reject_context_add_token(false).is_ok());
    }

    #[test]
    fn operator_start_job_body_derives_deterministic_name_from_idempotency_key() {
        let parse = |key: &str| {
            let parsed = KubeadpCli::try_parse_from([
                "kubeadp-cli",
                "--agent",
                "worker-a",
                "job",
                "start",
                "my-proj",
                "do the task",
                "--model",
                "m1",
                "--idempotency-key",
                key,
            ])
            .unwrap();
            let TopCommand::Job { command } = parsed.command else {
                panic!("expected Job");
            };
            let JobCommand::Start(args) = *command else {
                panic!("expected Start");
            };
            operator_start_job_body("worker-a", &args.start, None, Path::new(".")).unwrap()
        };

        let b1 = parse("req-123");
        let b2 = parse("req-123");
        let b3 = parse("req-456");
        let n1 = b1["name"].as_str().expect("name must be set");
        assert_eq!(n1, b2["name"].as_str().unwrap());
        assert_ne!(n1, b3["name"].as_str().unwrap());
        assert!(n1.starts_with("job-idem-"));
        assert!(n1.len() <= 63);
        assert!(n1
            .chars()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '-'));
    }

    #[test]
    fn start_arguments_hash_ignores_name_annotation_and_key_order() {
        let a: Value = serde_json::from_str(
            r#"{"name":"job-a","project":"p","agentRef":{"name":"w"},"addDirs":["/x"],"annotations":{"kubeadp.io/start-arguments":"old"}}"#,
        )
        .unwrap();
        let b: Value = serde_json::from_str(
            r#"{"addDirs":["/x"],"agentRef":{"name":"w"},"name":"job-b","project":"p"}"#,
        )
        .unwrap();
        assert_eq!(start_arguments_hash(&a), start_arguments_hash(&b));

        let mut c = b.clone();
        c["fromWorktree"] = json!("/tmp/wt");
        assert_ne!(start_arguments_hash(&b), start_arguments_hash(&c));

        let mut d = b.clone();
        d["addDirs"] = json!(["/y"]);
        assert_ne!(start_arguments_hash(&b), start_arguments_hash(&d));
    }

    #[test]
    fn start_job_with_idempotency_returns_existing_or_409_on_mismatch() {
        use std::io::Read;
        use std::net::TcpListener;

        fn spawn_conflict_server(
            existing_yaml: &str,
            existing_json: &str,
            expected_reqs: usize,
        ) -> (String, std::thread::JoinHandle<()>) {
            let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
            let addr = listener.local_addr().expect("addr");
            let existing_yaml = existing_yaml.to_string();
            let existing_json = existing_json.to_string();
            let handle = std::thread::spawn(move || {
                for stream in listener.incoming().take(expected_reqs).flatten() {
                    let mut stream = stream;
                    let mut buf = [0u8; 4096];
                    let _ = stream.read(&mut buf);
                    let req = String::from_utf8_lossy(&buf);
                    let (status, ctype, body) = if req.starts_with("POST ") {
                        (
                            "409 Conflict",
                            "application/json",
                            r#"{"error":"already exists"}"#.to_string(),
                        )
                    } else if req.contains("output=yaml") {
                        ("200 OK", "application/x-yaml", existing_yaml.clone())
                    } else {
                        ("200 OK", "application/json", existing_json.clone())
                    };
                    let resp = format!(
                        "HTTP/1.1 {status}\r\nContent-Type: {ctype}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes());
                }
            });
            (format!("http://{addr}"), handle)
        }

        let name = idempotency_job_name("k-1");
        let base_body = json!({
            "name": name,
            "agentRef": { "name": "worker-a" },
            "project": "my-proj",
            "description": "do the task",
            "model": "m1",
            "repository": "web",
            "addDirs": ["/dir-a"],
            "fromWorktree": "/wt-a",
        });
        let hash = start_arguments_hash(&base_body);
        let existing_yaml = format!(
            "apiVersion: kubeadp.io/v1alpha1\nkind: Job\nmetadata:\n  name: {name}\n  annotations:\n    {START_ARGUMENTS_ANNOTATION}: \"{hash}\"\n"
        );
        let existing_json = serde_json::to_string(&json!({
            "name": name,
            "namespace": "default",
            "agentRef": { "name": "worker-a" },
            "project": "my-proj",
            "description": "do the task",
            "model": "m1",
            "repository": "web",
        }))
        .unwrap();

        // Identical body (with different JSON key order) returns the existing job.
        let same_reordered: Value = serde_json::from_str(&format!(
            r#"{{"repository":"web","model":"m1","fromWorktree":"/wt-a","description":"do the task","project":"my-proj","addDirs":["/dir-a"],"agentRef":{{"name":"worker-a"}},"name":"{name}"}}"#
        ))
        .unwrap();
        let (url, h) = spawn_conflict_server(&existing_yaml, &existing_json, 3);
        let client = ClusterClient::new(url, None, None).unwrap();
        let got = start_job_with_idempotency(&client, "default", &same_reordered, Some("k-1"))
            .expect("same args must return existing job");
        h.join().unwrap();
        assert_eq!(got["name"], name);

        // Differing only in fromWorktree must be refused.
        let mut diff_wt = base_body.clone();
        diff_wt["fromWorktree"] = json!("/wt-b");
        let (url2, h2) = spawn_conflict_server(&existing_yaml, &existing_json, 2);
        let client2 = ClusterClient::new(url2, None, None).unwrap();
        let err_wt = start_job_with_idempotency(&client2, "default", &diff_wt, Some("k-1"))
            .expect_err("different fromWorktree must fail with 409");
        h2.join().unwrap();
        assert!(err_wt.to_string().contains("409"));

        // Differing only in addDirs must be refused.
        let mut diff_dirs = base_body.clone();
        diff_dirs["addDirs"] = json!(["/dir-b"]);
        let (url3, h3) = spawn_conflict_server(&existing_yaml, &existing_json, 2);
        let client3 = ClusterClient::new(url3, None, None).unwrap();
        let err_dirs = start_job_with_idempotency(&client3, "default", &diff_dirs, Some("k-1"))
            .expect_err("different addDirs must fail with 409");
        h3.join().unwrap();
        assert!(err_dirs.to_string().contains("409"));

        // Existing object without the annotation counts as different.
        let no_ann_yaml =
            format!("apiVersion: kubeadp.io/v1alpha1\nkind: Job\nmetadata:\n  name: {name}\n");
        let (url4, h4) = spawn_conflict_server(&no_ann_yaml, &existing_json, 2);
        let client4 = ClusterClient::new(url4, None, None).unwrap();
        let err_no_ann = start_job_with_idempotency(&client4, "default", &base_body, Some("k-1"))
            .expect_err("missing start-arguments annotation must fail with 409");
        h4.join().unwrap();
        assert!(err_no_ann.to_string().contains("409"));
    }

    #[test]
    fn auth_status_formats_env_and_env_file_sources() {
        let env_tok = auth::ResolvedToken {
            token: "secret".to_string(),
            source: auth::TokenSource::Env,
        };
        let text = format_auth_status(Some(&env_tok), false).unwrap();
        assert!(text.contains("KUBEADP_TOKEN"));
        assert!(!text.contains("secret"));
        let j: Value = serde_json::from_str(&format_auth_status(Some(&env_tok), true).unwrap())
            .expect("valid json");
        assert_eq!(j["source"], "KUBEADP_TOKEN");

        let file_tok = auth::ResolvedToken {
            token: "secret".to_string(),
            source: auth::TokenSource::EnvFile(std::path::PathBuf::from("/run/tok")),
        };
        let text = format_auth_status(Some(&file_tok), false).unwrap();
        assert!(text.contains("KUBEADP_TOKEN_FILE (/run/tok)"));
        assert!(!text.contains("secret"));
        let j: Value = serde_json::from_str(&format_auth_status(Some(&file_tok), true).unwrap())
            .expect("valid json");
        assert_eq!(j["source"], "KUBEADP_TOKEN_FILE (/run/tok)");
    }
}
