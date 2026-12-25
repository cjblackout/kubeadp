//! Nested sub-menu CLI surface for `kubeadp-cli` (Phase C1).
//!
//! Exposes the worker verbs under nested sub-menus (`job`, `quota`,
//! `worker`) and delegates directly to `crate::cli::Cli` / `crate::cli::client::dispatch`
//! without duplicating command logic.

use clap::{Args, Parser, Subcommand};
use serde_json::Value;

use crate::cli::cluster::{ClusterClient, OutputFormat, ResourceKind};
use crate::cli::config::{AuthMethod, CliConfig, ContextEntry};
use crate::cli::{
    auth, client, config, AuthArgs, CatArgs, CleanArgs, Cli, Commands, CommitArgs, DiffArgs,
    DiscardArgs, ExportArgs, FilesArgs, GcArgs, GlobalOpts, InfoArgs, InitArgs, JobIdArg, ListArgs,
    MessageArgs, ModelsArgs, PauseArgs, ProjectsArgs, QuotaArgs, RemoteControlArgs, RepairArgs,
    ResultArgs, RetryArgs, RevertArgs, ReviewArgs, StartArgs, TailOpts, WaitArgs, WatchOpts,
};

/// The build version reported by `kubeadp-cli --version`: baked in from
/// `KUBEADP_VERSION` at build time, `dev` otherwise.
const fn cli_version() -> &'static str {
    crate::build_version()
}

/// kubeadp-cli: unified CLI for kubeadp
#[derive(Debug, Parser)]
#[command(
    name = "kubeadp-cli",
    author,
    version = cli_version(),
    about = "Unified CLI for kubeadp (worker and cluster planes)",
    long_about = None
)]
pub struct KubeadpCli {
    #[command(flatten)]
    pub global_opts: GlobalOpts,

    /// Operator server base URL (cluster plane)
    #[arg(global = true, long, env = "KUBEADP_SERVER")]
    pub server: Option<String>,

    /// Bearer token for operator server authentication
    #[arg(global = true, long, env = "KUBEADP_TOKEN")]
    pub token: Option<String>,

    /// Target Kubernetes namespace (overrides active context)
    #[arg(global = true, short = 'n', long)]
    pub namespace: Option<String>,

    /// Target Agent name when proxying worker-plane verbs through the operator
    #[arg(global = true, long)]
    pub agent: Option<String>,

    #[command(subcommand)]
    pub command: TopCommand,
}

#[derive(Debug, Subcommand)]
pub enum TopCommand {
    /// Get cluster resources (agents, jobs, templates, sessions, projects, teams)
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
    /// Authenticate with the operator server
    Auth {
        #[command(subcommand)]
        command: AuthSubcommand,
    },
    /// Agent cluster-plane operations
    Agent {
        #[command(subcommand)]
        command: AgentCommand,
    },
    /// CronJob cluster-plane operations
    Cronjob {
        #[command(subcommand)]
        command: CronjobCommand,
    },
    /// AgentSession cluster-plane operations
    Session {
        #[command(subcommand)]
        command: SessionCommand,
    },
    /// Team inspection operations
    Team {
        #[command(subcommand)]
        command: TeamCommand,
    },
    /// AgentTemplate cluster-plane operations
    Template {
        #[command(subcommand)]
        command: TemplateCommand,
    },
    /// A2A mesh operations (directory, policies, audit)
    A2a {
        #[command(subcommand)]
        command: A2aCommand,
    },
    /// Job lifecycle and inspection commands
    Job {
        #[command(subcommand)]
        command: Box<JobCommand>,
    },
    /// Quota inspection commands
    Quota {
        #[command(subcommand)]
        command: QuotaCommand,
    },
    /// Worker daemon management commands
    Worker {
        #[command(subcommand)]
        command: WorkerCommand,
    },
    /// Print shell completion scripts
    Completion,
    /// Print the kubeadp-cli version
    Version,
}

#[derive(Debug, Args)]
pub struct GetArgs {
    /// Resource type (agents, jobs, templates, sessions, projects, teams)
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
    /// Resource type (agents, jobs, templates, sessions, projects, teams)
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
    /// Resource type (agents, jobs, templates, sessions, projects, teams)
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
    /// Removed: use `kubeadp-cli session share <name>`
    Share { name: String },
    /// Removed: use `kubeadp-cli session unshare <name>`
    Unshare { name: String },
    /// Refresh an agent's quota
    QuotaRefresh { name: String },
    /// Attach to an agent's terminal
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
    /// Send a message to a session
    Message { name: String, message: String },
    /// Attach to a session's terminal
    Attach { name: String },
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
        /// Operator server URL (e.g. https://kubeadp.example.org)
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
        /// Read the bearer token from a file (never stored in config.toml)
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
    /// Show current principal (stub)
    Whoami,
    /// Clear any stored login state
    Logout,
}

#[derive(Debug, Subcommand)]
#[allow(clippy::large_enum_variant)]
pub enum JobCommand {
    /// Launch a new agent job in an isolated git worktree
    Start(StartArgs),
    /// Check status of a job
    Status(JobIdArg),
    /// Print captured log for a job (worker plane)
    Log(JobIdArg),
    /// Stop a running job (cluster plane)
    Stop { name: String },
    /// Stream a job's logs (cluster plane)
    Logs {
        name: String,
        /// Colorize output: auto|always|never
        #[arg(long, default_value = "auto")]
        color: String,
    },
    /// Follow a job's log file live
    Tail(TailOpts),
    /// Watch a job's structured progress
    Watch(WatchOpts),
    /// Show git diff inside the job's worktree
    Diff(DiffArgs),
    /// List all known jobs
    List(ListArgs),
    /// Remove a job's worktree and metadata
    Clean(CleanArgs),
    /// Terminate a running job process
    Kill(JobIdArg),
    /// Re-launch the job in the same worktree continuing the previous conversation
    Retry(RetryArgs),
    /// Wait for job(s) to reach a terminal state
    Wait(WaitArgs),
    /// Print a job's final result
    Result(ResultArgs),
    /// Review changes in a job's worktree
    Review(ReviewArgs),
    /// Commit changes in a job's worktree
    Commit(CommitArgs),
    /// List files in a job's worktree
    Files(FilesArgs),
    /// Print a file from a job's worktree
    Cat(CatArgs),
    /// Discard uncommitted changes in a job's worktree
    Discard(DiscardArgs),
    /// Export a job's conversation/session
    Export(ExportArgs),
    /// Interrupt a running job
    Interrupt(JobIdArg),
    /// Pause or resume a job
    Pause(PauseArgs),
    /// Send a message to a job
    Message(MessageArgs),
    /// Fork a job
    Fork(JobIdArg),
    /// Compact a job's conversation
    Compact(JobIdArg),
    /// Revert a job's changes
    Revert(RevertArgs),
    /// Show a job's todo list
    Todo(JobIdArg),
}

#[derive(Debug, Subcommand)]
pub enum QuotaCommand {
    /// Show the worker quota
    Show(QuotaArgs),
    /// Refresh an agent's quota via the operator, or a worker directly with --remote
    Refresh { agent: Option<String> },
    /// Override quota for a job via the operator
    Override { job: String },
}

#[derive(Debug, Subcommand)]
pub enum WorkerCommand {
    /// Runtime setup: ensures the server is authenticated and job state directories exist
    Init(InitArgs),
    /// List the projects `job start <PROJECT>` accepts
    Projects(ProjectsArgs),
    /// Show server health and job capability snapshot
    Info(InfoArgs),
    /// List the models the worker can use
    Models(ModelsArgs),
    /// Repair a job's orphaned git worktree
    Repair(RepairArgs),
    /// Garbage collect terminal jobs older than configured age
    Gc(GcArgs),
    /// Manage worker authentication
    Auth(AuthArgs),
    /// Manage worker remote control
    RemoteControl(RemoteControlArgs),
}

impl KubeadpCli {
    /// Convert the nested `kubeadp-cli` worker-plane command tree into the
    /// underlying `Cli` struct so `client::dispatch` can execute it.
    pub fn into_legacy_cli(self) -> Cli {
        let command = match self.command {
            TopCommand::Job { command } => match *command {
                JobCommand::Start(a) => Commands::Start(a),
                JobCommand::Status(a) => Commands::Status(a),
                JobCommand::Log(a) => Commands::Log(a),
                JobCommand::Tail(a) => Commands::Tail(a),
                JobCommand::Watch(a) => Commands::Watch(a),
                JobCommand::Diff(a) => Commands::Diff(a),
                JobCommand::List(a) => Commands::List(a),
                JobCommand::Clean(a) => Commands::Clean(a),
                JobCommand::Kill(a) => Commands::Kill(a),
                JobCommand::Retry(a) => Commands::Retry(a),
                JobCommand::Wait(a) => Commands::Wait(a),
                JobCommand::Result(a) => Commands::Result(a),
                JobCommand::Review(a) => Commands::Review(a),
                JobCommand::Commit(a) => Commands::Commit(a),
                JobCommand::Files(a) => Commands::Files(a),
                JobCommand::Cat(a) => Commands::Cat(a),
                JobCommand::Discard(a) => Commands::Discard(a),
                JobCommand::Export(a) => Commands::Export(a),
                JobCommand::Interrupt(a) => Commands::Interrupt(a),
                JobCommand::Pause(a) => Commands::Pause(a),
                JobCommand::Message(a) => Commands::Message(a),
                JobCommand::Fork(a) => Commands::Fork(a),
                JobCommand::Compact(a) => Commands::Compact(a),
                JobCommand::Revert(a) => Commands::Revert(a),
                JobCommand::Todo(a) => Commands::Todo(a),
                JobCommand::Stop { .. } | JobCommand::Logs { .. } => {
                    unreachable!("cluster job verbs handled before into_legacy_cli")
                }
            },
            TopCommand::Quota { command } => match command {
                QuotaCommand::Show(a) => Commands::Quota(a),
                QuotaCommand::Refresh { .. } | QuotaCommand::Override { .. } => {
                    unreachable!("cluster quota commands handled before into_legacy_cli")
                }
            },
            TopCommand::Worker { command } => match command {
                WorkerCommand::Init(a) => Commands::Init(a),
                WorkerCommand::Projects(a) => Commands::Projects(a),
                WorkerCommand::Info(a) => Commands::Info(a),
                WorkerCommand::Models(a) => Commands::Models(a),
                WorkerCommand::Repair(a) => Commands::Repair(a),
                WorkerCommand::Gc(a) => Commands::Gc(a),
                WorkerCommand::Auth(a) => Commands::Auth(a),
                WorkerCommand::RemoteControl(a) => Commands::RemoteControl(a),
            },
            TopCommand::Get(_)
            | TopCommand::Describe(_)
            | TopCommand::List(_)
            | TopCommand::Config { .. }
            | TopCommand::Auth { .. }
            | TopCommand::Agent { .. }
            | TopCommand::Cronjob { .. }
            | TopCommand::Session { .. }
            | TopCommand::Team { .. }
            | TopCommand::Template { .. }
            | TopCommand::A2a { .. }
            | TopCommand::Completion
            | TopCommand::Version => {
                unreachable!("cluster/config/auth commands are handled before into_legacy_cli")
            }
        };
        Cli {
            global_opts: self.global_opts,
            command,
        }
    }

    /// Execute any `kubeadp-cli` command (cluster plane, config, auth, or worker plane).
    pub fn execute(self) -> anyhow::Result<()> {
        let global_json = self.global_opts.json;
        let eff_output = |o: OutputFormat| if global_json { OutputFormat::Json } else { o };
        match self.command {
            TopCommand::Config { command } => run_config_command(command),
            TopCommand::Auth { command } => run_auth_command(
                command,
                self.token.as_deref(),
                self.server.as_deref(),
                self.namespace.as_deref(),
            ),
            TopCommand::Get(args) => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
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
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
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
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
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
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(&server, tok.clone(), ca_bundle.as_deref())?;
                match command {
                    AgentCommand::Suspend { name } => {
                        let v = client.post_json(
                            &format!("/api/v1/namespaces/{}/agents/{}/suspend", ns, name),
                            None,
                        )?;
                        println!("{}", serde_json::to_string_pretty(&v)?);
                    }
                    AgentCommand::Resume { name } => {
                        let v = client.post_json(
                            &format!("/api/v1/namespaces/{}/agents/{}/resume", ns, name),
                            None,
                        )?;
                        println!("{}", serde_json::to_string_pretty(&v)?);
                    }
                    AgentCommand::Share { name: _ } => {
                        return Err(anyhow::anyhow!(
                            "agent share was removed; use: kubeadp-cli session share <name>"
                        ));
                    }
                    AgentCommand::Unshare { name: _ } => {
                        return Err(anyhow::anyhow!(
                            "agent unshare was removed; use: kubeadp-cli session unshare <name>"
                        ));
                    }
                    AgentCommand::QuotaRefresh { name } => {
                        let v = client.post_json(
                            &format!("/api/v1/namespaces/{}/agents/{}/quota/refresh", ns, name),
                            None,
                        )?;
                        println!("{}", serde_json::to_string_pretty(&v)?);
                    }
                    AgentCommand::Quota { name } => {
                        let v = client.get_json(&format!(
                            "/api/v1/namespaces/{}/agents/{}/quota",
                            ns, name
                        ))?;
                        println!("{}", serde_json::to_string_pretty(&v)?);
                    }
                    AgentCommand::Attach { name } => {
                        crate::cli::terminal::attach_terminal(
                            &server,
                            &format!("/api/v1/namespaces/{}/agents/{}/terminal", ns, name),
                            tok.as_deref(),
                        )?;
                    }
                }
                Ok(())
            }
            TopCommand::Cronjob { command } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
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
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(&server, tok.clone(), ca_bundle.as_deref())?;
                match command {
                    SessionCommand::Ls => crate::cli::cluster::run_get(
                        &client,
                        ResourceKind::Sessions,
                        None,
                        &ns,
                        false,
                        eff_output(OutputFormat::Table),
                        false,
                    )?,
                    SessionCommand::Get { name } => crate::cli::cluster::run_get(
                        &client,
                        ResourceKind::Sessions,
                        Some(&name),
                        &ns,
                        false,
                        eff_output(OutputFormat::Yaml),
                        false,
                    )?,
                    SessionCommand::Apply(args) => {
                        let agent_name = self.agent.as_deref().ok_or_else(|| {
                            anyhow::anyhow!(
                                "--agent <NAME> is required to create a session (the agent that hosts it)"
                            )
                        })?;
                        let mut body = serde_json::json!({
                            "displayName": args.display_name,
                            "agentName": agent_name,
                            "project": args.project,
                        });
                        if let Some(n) = &args.name {
                            body["name"] = serde_json::Value::String(n.clone());
                        }
                        let v = client.post_json(
                            &format!("/api/v1/namespaces/{}/agentsessions/", ns),
                            Some(&body),
                        )?;
                        let created = v
                            .get("name")
                            .and_then(serde_json::Value::as_str)
                            .unwrap_or("");
                        println!(
                            "Session \"{}\" created on agent \"{}\".",
                            created, agent_name
                        );
                        println!("{}", serde_json::to_string_pretty(&v)?);
                    }
                    SessionCommand::Delete { name } => {
                        crate::cli::client::confirm_deletion(
                            self.global_opts.yes,
                            &format!("Delete session \"{}\"?", name),
                        )?;
                        let v = client.delete_json(&format!(
                            "/api/v1/namespaces/{}/agentsessions/{}",
                            ns, name
                        ))?;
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
                    }
                    SessionCommand::Message { name, message } => {
                        let v = client.post_json(
                            &format!("/api/v1/namespaces/{}/agentsessions/{}/message", ns, name),
                            Some(&serde_json::json!({ "text": message })),
                        )?;
                        println!("{}", serde_json::to_string_pretty(&v)?);
                    }
                    SessionCommand::Logs { name } => {
                        let text = client.get_text(&format!(
                            "/api/v1/namespaces/{}/agentsessions/{}/log",
                            ns, name
                        ))?;
                        print!("{}", text);
                    }
                    SessionCommand::Attach { name } => {
                        crate::cli::terminal::attach_terminal(
                            &server,
                            &format!("/api/v1/namespaces/{}/agentsessions/{}/terminal", ns, name),
                            tok.as_deref(),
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
                            crate::cli::client::confirm_deletion(
                                self.global_opts.yes,
                                &format!(
                                    "Allow everybody with the link to type into session \"{}\"?",
                                    name
                                ),
                            )?;
                        }
                        let body = build_session_share_body(
                            expires_in.as_deref(),
                            &allowed_ips,
                            allow_typing,
                        );
                        let path =
                            format!("/api/v1/namespaces/{}/agentsessions/{}/share", ns, name);
                        client.post_json(&path, Some(&body))?;
                        let v = client.get_json(&path)?;
                        if self.global_opts.json || output == "json" {
                            println!("{}", serde_json::to_string_pretty(&v)?);
                        } else {
                            println!("{}", format_session_share_text(&server, &v));
                        }
                    }
                    SessionCommand::Unshare { name, output } => {
                        crate::cli::client::confirm_deletion(
                            self.global_opts.yes,
                            &format!(
                                "Disable the share link of session \"{}\"? The current shared URL stops working and cannot be restored.",
                                name
                            ),
                        )?;
                        let path =
                            format!("/api/v1/namespaces/{}/agentsessions/{}/share", ns, name);
                        let v = client.delete_json(&path)?;
                        if self.global_opts.json || output == "json" {
                            println!("{}", serde_json::to_string_pretty(&v)?);
                        } else {
                            println!("State: disabled");
                        }
                    }
                }
                Ok(())
            }
            TopCommand::Team { command } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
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
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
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
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                run_a2a_command(&client, &ns, command, global_json)
            }
            TopCommand::Completion => {
                print_completion();
                Ok(())
            }
            TopCommand::Version => {
                println!("{}", cli_version());
                Ok(())
            }
            TopCommand::Job { command } if matches!(*command, JobCommand::Stop { .. }) => {
                let JobCommand::Stop { name } = *command else {
                    unreachable!()
                };
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                let v = client.post_json(
                    &format!("/api/v1/namespaces/{}/jobs/{}/stop", ns, name),
                    None,
                )?;
                println!("{}", serde_json::to_string_pretty(&v)?);
                Ok(())
            }
            TopCommand::Job { command } if matches!(*command, JobCommand::Logs { .. }) => {
                let JobCommand::Logs { name, color } = *command else {
                    unreachable!()
                };
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                let text = client.get_text(&format!(
                    "/api/v1/namespaces/{}/jobs/{}/logs?follow=false",
                    ns, name
                ))?;
                print!("{}", strip_sse_to_lines(&text, &color));
                Ok(())
            }
            TopCommand::Quota {
                command: QuotaCommand::Refresh { agent },
            } => {
                if let Some(remote_url) = self.global_opts.remote.as_deref() {
                    let client = ClusterClient::new(remote_url, self.token.clone(), None)?;
                    let v = client.post_json("/api/v1/quota/refresh", None)?;
                    println!("{}", serde_json::to_string_pretty(&v)?);
                    return Ok(());
                }
                let agent = agent.ok_or_else(|| {
                    anyhow::anyhow!(
                        "agent name is required unless --remote is specified (e.g. kubeadp-cli quota refresh <agent>)"
                    )
                })?;
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                let v = client.post_json(
                    &format!("/api/v1/namespaces/{}/agents/{}/quota/refresh", ns, agent),
                    None,
                )?;
                println!("{}", serde_json::to_string_pretty(&v)?);
                Ok(())
            }
            TopCommand::Quota {
                command: QuotaCommand::Override { job },
            } => {
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                let v = client.post_json(
                    &format!("/api/v1/namespaces/{}/jobs/{}/quota-override", ns, job),
                    None,
                )?;
                println!("{}", serde_json::to_string_pretty(&v)?);
                Ok(())
            }
            TopCommand::Job { .. } | TopCommand::Quota { .. } | TopCommand::Worker { .. } => {
                if let Some(remote_url) = self.global_opts.remote.clone() {
                    let legacy_cli = self.into_legacy_cli();
                    client::dispatch(&legacy_cli, &remote_url);
                }
                let (server, ns, ca_bundle) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let agent_name = self.agent.as_deref().ok_or_else(|| {
                    anyhow::anyhow!(
                        "--agent <NAME> is required when proxying worker-plane commands through the operator (or pass --remote <URL> for break-glass direct access)"
                    )
                })?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok, ca_bundle.as_deref())?;
                dispatch_worker_via_operator(
                    &client,
                    &ns,
                    agent_name,
                    self.command,
                    self.global_opts.yes,
                )
            }
        }
    }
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
                "no operator server configured: pass --server <URL>, set KUBEADP_SERVER, or add a context with `kubeadp-cli config context add`"
            )
        })?;

    let namespace = flag_namespace
        .map(ToString::to_string)
        .or_else(|| active.map(|c| c.namespace.clone()))
        .unwrap_or_else(|| "default".to_string());

    // A custom CA bundle comes from the active context only when the target
    // itself came from that context (an override on the command line drops the
    // context's own bundle). For every https target — on the command line or
    // from a context without a bundle of its own — fall back to the
    // operator-injected CA file (set by the controller in every agent pod), so
    // `kubeadp-cli` inside a run — where the server typically comes from
    // `--server` or `KUBEADP_SERVER` — trusts the operator TLS certificate too.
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

fn run_config_command(cmd: ConfigCommand) -> anyhow::Result<()> {
    let path = config::config_path()?;
    let mut cfg = CliConfig::load_from(&path)?;
    match cmd {
        ConfigCommand::View => {
            println!("{}", toml::to_string_pretty(&cfg)?);
        }
        ConfigCommand::Context { command } => match command {
            ContextCommand::List => {
                if cfg.contexts.is_empty() {
                    println!("No contexts configured.");
                } else {
                    for (name, ctx) in &cfg.contexts {
                        let marker = if cfg.current_context.as_deref() == Some(name.as_str()) {
                            "*"
                        } else {
                            " "
                        };
                        println!("{} {}\t{}\t{}", marker, name, ctx.server, ctx.namespace);
                    }
                }
            }
            ContextCommand::Use { name } => {
                cfg.use_context(&name)?;
                cfg.save_to(&path)?;
                println!("Switched to context \"{}\".", name);
            }
            ContextCommand::Add {
                name,
                server,
                namespace,
                auth_method,
                ca_bundle,
                use_now,
            } => {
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
                        server,
                        namespace,
                        auth_method: method,
                        ca_bundle,
                    },
                    use_now,
                );
                cfg.save_to(&path)?;
                println!("Context \"{}\" saved.", name);
            }
            ContextCommand::Delete { name } => {
                cfg.delete_context(&name)?;
                cfg.save_to(&path)?;
                println!("Context \"{}\" deleted.", name);
            }
        },
    }
    Ok(())
}

/// Verifies credentials against `server`'s `GET /api/v1/info` endpoint before
/// persisting the context to `path`. Refuses `oidc` (no interactive CLI OIDC
/// flow), refuses invalid/unreachable/untrusted servers, and never stores the
/// bearer token inside `config.toml`.
fn login_and_save_context(
    path: &std::path::Path,
    server: &str,
    name: Option<&str>,
    namespace: &str,
    ca_bundle: Option<&str>,
    auth_method: &str,
    token: Option<String>,
) -> anyhow::Result<(String, String, String)> {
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
    let client = ClusterClient::new(server, token, effective_ca.as_deref())?;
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
        },
        true,
    );
    cfg.save_to(path)?;
    Ok((ctx_name, user, mode))
}

fn read_login_token(
    auth_method: &str,
    token_file: Option<&std::path::Path>,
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
    Ok(auth::resolve_bearer_token(flag_token)?.map(|r| r.token))
}

fn run_auth_command(
    cmd: AuthSubcommand,
    flag_token: Option<&str>,
    flag_server: Option<&str>,
    flag_namespace: Option<&str>,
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
                token,
            )?;
            println!(
                "Logged in to {} as {} (auth mode: {}, context \"{}\", namespace \"{}\").",
                server.trim(),
                user,
                mode,
                ctx_name,
                namespace.trim()
            );
            Ok(())
        }
        AuthSubcommand::Whoami => {
            let (server, ns, ca_bundle) = resolve_cluster_target(flag_server, flag_namespace)?;
            let tok = auth::resolve_bearer_token(flag_token)?.map(|r| r.token);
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
                "User: {}\nAuth mode: {}\nServer: {}\nNamespace: {}",
                user, mode, server, ns
            );
            Ok(())
        }
        AuthSubcommand::Logout => {
            let path = config::config_path()?;
            let mut cfg = CliConfig::load_from(&path)?;
            if let Some(active) = cfg.current_context.clone() {
                cfg.delete_context(&active)?;
                cfg.save_to(&path)?;
                println!("Logged out: removed active context \"{}\".", active);
            } else {
                println!("No active context configured; nothing to remove.");
            }
            Ok(())
        }
        AuthSubcommand::Status | AuthSubcommand::Token => {
            match auth::resolve_bearer_token(flag_token)? {
                Some(res) => {
                    println!(
                        "Authenticated (source: {:?}, token: <redacted>)",
                        res.source
                    );
                }
                None => {
                    println!("No credential resolved.");
                }
            }
            Ok(())
        }
    }
}

fn dispatch_worker_via_operator(
    client: &ClusterClient,
    ns: &str,
    agent: &str,
    command: TopCommand,
    yes: bool,
) -> anyhow::Result<()> {
    let base = format!("/api/v1/namespaces/{}/agents/{}/worker", ns, agent);
    match command {
        TopCommand::Quota {
            command: QuotaCommand::Show(_),
        } => {
            let v = client.get_json(&format!("{}/quota", base))?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        TopCommand::Worker { command } => match command {
            WorkerCommand::Info(_) => {
                let v = client.get_json(&format!("{}/info", base))?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            WorkerCommand::Models(_) => {
                let v = client.get_json(&format!("{}/models", base))?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            WorkerCommand::Projects(_) => {
                let v = client.get_json(&format!("{}/projects", base))?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            WorkerCommand::Gc(args) => {
                if !args.dry_run {
                    crate::cli::client::confirm_deletion(
                        yes,
                        "Run garbage collection (remove stale terminal jobs and their worktrees)?",
                    )?;
                }
                let body = crate::cli::client::gc_body(&args);
                let v = client.post_json(&format!("{}/gc", base), Some(&body))?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            WorkerCommand::Init(args) => {
                let body = crate::cli::client::init_body(&args);
                let v = client.post_json(&format!("{}/init", base), Some(&body))?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            WorkerCommand::Repair(args) => {
                if !args.all {
                    return Err(anyhow::anyhow!(
                        "the operator repairs all jobs of an agent: use --all, or --remote <URL> for one job"
                    ));
                }
                let v = client.post_json(&format!("{}/jobs/repair", base), None)?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            WorkerCommand::Auth(_) | WorkerCommand::RemoteControl(_) => {
                return Err(anyhow::anyhow!(
                    "use --remote <URL> for interactive worker auth/remote-control commands"
                ));
            }
        },
        TopCommand::Job { command } => match *command {
            JobCommand::List(_) => {
                let v = client.get_json(&format!("{}/jobs", base))?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            JobCommand::Start(args) => {
                let cwd = std::env::current_dir()?;
                let body = operator_start_job_body(agent, &args, &cwd)?;
                let v =
                    client.post_json(&format!("/api/v1/namespaces/{}/jobs", ns), Some(&body))?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            _ => {
                return Err(anyhow::anyhow!(
                    "use --remote <URL> for this worker job command"
                ));
            }
        },
        _ => unreachable!(),
    }
    Ok(())
}

/// Converts CLI `StartArgs` (resolved against `caller_cwd`) into the operator
/// server's `CreateJobRequest` JSON for `POST /api/v1/namespaces/{ns}/jobs`.
/// Reuses `client::start_body` for `@file` prompt and `--from-patch` file
/// resolution so both paths share identical local input handling.
fn operator_start_job_body(
    agent: &str,
    args: &crate::core::args::StartArgs,
    caller_cwd: &std::path::Path,
) -> anyhow::Result<serde_json::Value> {
    let worker = crate::cli::client::start_body(args, caller_cwd)?;
    let mut out = serde_json::json!({
        "agentRef": { "name": agent },
        "project": worker.get("project").cloned().unwrap_or_default(),
        "description": worker.get("prompt").cloned().unwrap_or_default(),
    });
    let dst = out.as_object_mut().expect("object literal");
    if let Some(true) = worker.get("sandbox").and_then(|v| v.as_bool()) {
        dst.insert("sandbox".to_string(), serde_json::json!(true));
    }
    if let Some(true) = worker.get("plan").and_then(|v| v.as_bool()) {
        dst.insert("plan".to_string(), serde_json::json!(true));
    }
    for (src_key, dst_key) in [
        ("git_ref", "gitRef"),
        ("model", "model"),
        ("effort", "effort"),
        ("add_dirs", "addDirs"),
        ("print_timeout", "printTimeout"),
        ("max_runtime", "maxRuntime"),
        ("proxy", "proxy"),
        ("from_worktree", "fromWorktree"),
    ] {
        if let Some(v) = worker.get(src_key) {
            dst.insert(dst_key.to_string(), v.clone());
        }
    }
    if let Some(patch_text) = worker.get("from_patch_content") {
        dst.insert(
            "fromPatch".to_string(),
            serde_json::json!({ "text": patch_text }),
        );
    }
    let mut hs = serde_json::Map::new();
    if let Some(v) = worker.get("hindsight").and_then(|v| v.as_str()) {
        hs.insert("enabled".to_string(), serde_json::json!(v == "on"));
    }
    if let Some(v) = worker.get("hindsight_query") {
        hs.insert("query".to_string(), v.clone());
    }
    if let Some(v) = worker.get("hindsight_turn_sync") {
        hs.insert("turnSync".to_string(), v.clone());
    }
    if !hs.is_empty() {
        dst.insert("hindsight".to_string(), serde_json::Value::Object(hs));
    }
    Ok(out)
}

/// Emit static shell completion scripts (no external completion-generator
/// dependency): bash and zsh complete the top-level submenus and their verbs.
fn print_completion() {
    let top = "get describe list config auth agent cronjob session team template job quota worker completion version";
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
    println!("    agent) COMPREPLY=( $(compgen -W 'suspend resume quota quota-refresh attach' -- \"$cur\") ); return 0 ;;");
    println!("    cronjob) COMPREPLY=( $(compgen -W 'trigger suspend resume' -- \"$cur\") ); return 0 ;;");
    println!("    session) COMPREPLY=( $(compgen -W 'ls get apply delete start stop restart logs message attach share unshare' -- \"$cur\") ); return 0 ;;");
    println!("    team) COMPREPLY=( $(compgen -W 'ls describe' -- \"$cur\") ); return 0 ;;");
    println!("    template) COMPREPLY=( $(compgen -W 'get describe' -- \"$cur\") ); return 0 ;;");
    println!(
        "    job) COMPREPLY=( $(compgen -W '{}' -- \"$cur\") ); return 0 ;;",
        verbs(&[
            "start",
            "status",
            "log",
            "stop",
            "logs",
            "tail",
            "watch",
            "diff",
            "list",
            "clean",
            "kill",
            "retry",
            "wait",
            "result",
            "review",
            "commit",
            "files",
            "cat",
            "discard",
            "export",
            "interrupt",
            "pause",
            "message",
            "fork",
            "compact",
            "revert",
            "todo"
        ])
    );
    println!(
        "    quota) COMPREPLY=( $(compgen -W 'show refresh override' -- \"$cur\") ); return 0 ;;"
    );
    println!(
        "    worker) COMPREPLY=( $(compgen -W '{}' -- \"$cur\") ); return 0 ;;",
        verbs(&[
            "init",
            "projects",
            "info",
            "models",
            "repair",
            "gc",
            "auth",
            "remote-control"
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
    println!("_kubeadp_cli_top=({})", {
        let t: Vec<&str> = top.split(' ').collect();
        t.join(" ")
    });
    println!("_kubeadp_cli() {{");
    println!("  local -a cmds");
    println!("  cmds=({})", {
        let t: Vec<&str> = top.split(' ').collect();
        t.join(" ")
    });
    println!("  _describe 'command' cmds");
    println!("}}");
    println!("compdef _kubeadp_cli kubeadp-cli");
}

/// Convert the server's job-log SSE stream into plain lines. Each `data: {}`
/// JSON event (types.LogEvent) is decoded and its `content` or `message`
/// printed; ANSI escape sequences are stripped when `color != always` unless
/// `NO_COLOR` is set.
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

#[cfg(test)]
mod tests {
    use super::*;
    use clap::CommandFactory;

    #[test]
    fn help_renders_nested_submenus() {
        let mut cmd = KubeadpCli::command();
        let help = cmd.render_help().to_string();
        assert!(help.contains("job"));
        assert!(help.contains("quota"));
        assert!(help.contains("worker"));
    }

    /// Recursively collect every user-facing help string from the clap tree
    /// rooted at `cmd`: each command's `about`/`long_about` (keyed by the
    /// command path) and each argument's `help`/`long_help` (keyed by
    /// `{command path}::{arg id}`).
    fn collect_help_strings(cmd: &clap::Command, path: &str, out: &mut Vec<(String, String)>) {
        if let Some(about) = cmd.get_about() {
            out.push((path.to_string(), about.to_string()));
        }
        if let Some(long_about) = cmd.get_long_about() {
            out.push((path.to_string(), long_about.to_string()));
        }
        for arg in cmd.get_arguments() {
            let key = format!("{}::{}", path, arg.get_id().as_ref());
            if let Some(help) = arg.get_help() {
                out.push((key.clone(), help.to_string()));
            }
            if let Some(long_help) = arg.get_long_help() {
                out.push((key, long_help.to_string()));
            }
        }
        for sub in cmd.get_subcommands() {
            let sub_path = if path.is_empty() {
                sub.get_name().to_string()
            } else {
                format!("{path} {}", sub.get_name())
            };
            collect_help_strings(sub, &sub_path, out);
        }
    }

    #[test]
    fn help_uses_worker_wording_not_legacy_or_single_engine() {
        // Both the nested `kubeadp-cli` surface and the worker-plane `Cli`
        // share the per-command arg structs, so both trees are checked.
        let mut strings = Vec::new();
        for root in [KubeadpCli::command(), Cli::command()] {
            collect_help_strings(&root, "", &mut strings);
        }
        assert!(
            !strings.is_empty(),
            "expected the help tree to have content"
        );

        for (path, s) in &strings {
            let lower = s.to_lowercase();
            assert!(
                !lower.contains("agent-run"),
                "help for `{path}` still names the legacy 'agent-run' API: {s}"
            );
            assert!(
                !lower.contains("agy"),
                "help for `{path}` uses the forbidden 'agy' shorthand: {s}"
            );
            if lower.contains("antigravity") {
                // "Antigravity remote-control daemon" is a named Antigravity
                // feature (a proper noun, not a claim that it is the only
                // engine); `--engine` docs list engine ids as value examples.
                let approved =
                    s.contains("Antigravity remote-control daemon") || lower.contains("engine");
                assert!(
                    approved,
                    "help for `{path}` names Antigravity as the engine: {s}"
                );
            }
        }

        // The message that this client talks to "the kubeadp worker" lives on
        // the shared global --remote flag (present on both surfaces).
        let remotes: Vec<&String> = strings
            .iter()
            .filter(|(key, _)| key.ends_with("::remote"))
            .map(|(_, s)| s)
            .collect();
        assert!(!remotes.is_empty(), "expected a --remote help entry");
        for s in remotes {
            assert!(
                s.contains("kubeadp worker"),
                "--remote help should say 'kubeadp worker', got: {s}"
            );
        }
    }

    #[test]
    fn parses_job_status_and_delegates() {
        let parsed = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "--remote",
            "http://127.0.0.1:8002",
            "job",
            "status",
            "job-123",
        ])
        .expect("parse job status");
        let legacy = parsed.into_legacy_cli();
        assert!(matches!(legacy.command, Commands::Status(_)));
    }

    #[test]
    fn parses_quota_show_and_worker_info() {
        let q = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "--remote",
            "http://127.0.0.1:8002",
            "quota",
            "show",
        ])
        .expect("parse quota show");
        assert!(matches!(q.into_legacy_cli().command, Commands::Quota(_)));

        let w = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "--remote",
            "http://127.0.0.1:8002",
            "worker",
            "info",
        ])
        .expect("parse worker info");
        assert!(matches!(w.into_legacy_cli().command, Commands::Info(_)));
    }

    #[test]
    fn parses_session_and_job_cluster_verbs() {
        let s =
            KubeadpCli::try_parse_from(["kubeadp-cli", "session", "ls"]).expect("parse session ls");
        assert!(matches!(s.command, TopCommand::Session { .. }));

        let a = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "session",
            "apply",
            "sess-1",
            "--project",
            "web",
        ])
        .expect("parse session apply");
        assert!(matches!(
            a.command,
            TopCommand::Session {
                command: SessionCommand::Apply { .. }
            }
        ));

        let m =
            KubeadpCli::try_parse_from(["kubeadp-cli", "session", "message", "sess-1", "hello"])
                .expect("parse session message");
        assert!(matches!(
            m.command,
            TopCommand::Session {
                command: SessionCommand::Message { .. }
            }
        ));

        let stop = KubeadpCli::try_parse_from(["kubeadp-cli", "job", "stop", "j-1"])
            .expect("parse job stop");
        assert!(matches!(
            stop.command,
            TopCommand::Job { command } if matches!(*command, JobCommand::Stop { .. })
        ));

        let logs = KubeadpCli::try_parse_from(["kubeadp-cli", "job", "logs", "j-1"])
            .expect("parse job logs");
        assert!(matches!(
            logs.command,
            TopCommand::Job { command } if matches!(*command, JobCommand::Logs { .. })
        ));
    }

    #[test]
    fn session_apply_carries_display_name() {
        let a = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "session",
            "apply",
            "sess-1",
            "--display-name",
            "My Session",
            "--project",
            "web",
        ])
        .expect("parse session apply with display name");
        match a.command {
            TopCommand::Session {
                command: SessionCommand::Apply(args),
            } => {
                assert_eq!(args.name.as_deref(), Some("sess-1"));
                assert_eq!(args.display_name.as_deref(), Some("My Session"));
                assert_eq!(args.project, "web");
            }
            other => panic!("unexpected command: {other:?}"),
        }

        // The object name is optional when a display name is given; the
        // server derives the object name from the display name.
        let d = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "session",
            "apply",
            "--display-name",
            "My Session",
            "--project",
            "web",
        ])
        .expect("parse session apply with display name only");
        match d.command {
            TopCommand::Session {
                command: SessionCommand::Apply(args),
            } => {
                assert_eq!(args.name, None);
                assert_eq!(args.display_name.as_deref(), Some("My Session"));
                assert_eq!(args.project, "web");
            }
            other => panic!("unexpected command: {other:?}"),
        }

        // Neither name nor display name is a usable session identity.
        assert!(KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "session",
            "apply",
            "--project",
            "web"
        ])
        .is_err());
    }

    #[test]
    fn parses_template_quota_and_completion() {
        let t = KubeadpCli::try_parse_from(["kubeadp-cli", "template", "get", "tpl-1"])
            .expect("parse template get");
        assert!(matches!(
            t.command,
            TopCommand::Template {
                command: TemplateCommand::Get(_)
            }
        ));

        let q = KubeadpCli::try_parse_from(["kubeadp-cli", "quota", "refresh", "ag-1"])
            .expect("parse quota refresh");
        assert!(matches!(
            q.command,
            TopCommand::Quota {
                command: QuotaCommand::Refresh { .. }
            }
        ));

        let c =
            KubeadpCli::try_parse_from(["kubeadp-cli", "completion"]).expect("parse completion");
        assert!(matches!(c.command, TopCommand::Completion));

        let v = KubeadpCli::try_parse_from(["kubeadp-cli", "version"]).expect("parse version");
        assert!(matches!(v.command, TopCommand::Version));

        let ag = KubeadpCli::try_parse_from(["kubeadp-cli", "agent", "quota", "ag-1"])
            .expect("parse agent quota");
        assert!(matches!(
            ag.command,
            TopCommand::Agent {
                command: AgentCommand::Quota { .. }
            }
        ));

        let lo = KubeadpCli::try_parse_from(["kubeadp-cli", "auth", "logout"])
            .expect("parse auth logout");
        assert!(matches!(
            lo.command,
            TopCommand::Auth {
                command: AuthSubcommand::Logout
            }
        ));
    }

    #[test]
    fn global_yes_flag_parses_anywhere_in_kubeadp_cli() {
        let cli = KubeadpCli::try_parse_from(["kubeadp-cli", "--yes", "worker", "gc"])
            .expect("parse should succeed");
        assert!(cli.global_opts.yes);

        // After the subcommand, via `global = true`.
        let cli = KubeadpCli::try_parse_from(["kubeadp-cli", "worker", "gc", "-y"])
            .expect("parse should succeed");
        assert!(cli.global_opts.yes);

        // Unset by default.
        let cli = KubeadpCli::try_parse_from(["kubeadp-cli", "worker", "gc"])
            .expect("parse should succeed");
        assert!(!cli.global_opts.yes);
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

    /// The context's CA bundle is only honoured when the server actually came
    /// from the active context. Overriding the server on the command line
    /// means the bundle (tied to the context's own server) must be ignored.
    #[test]
    fn ca_bundle_only_used_when_server_comes_from_context() {
        let _guard = crate::test_env_lock();
        let tmp = tempfile::tempdir().unwrap();
        let cfg_path = tmp.path().join("config.toml");
        std::fs::write(
            &cfg_path,
            r#"
current_context = "prod"

[contexts.prod]
server = "https://ctx.example.com"
namespace = "default"
ca_bundle = "/path/to/bundle.pem"
"#,
        )
        .unwrap();
        std::env::set_var("KUBEADP_CLI_CONFIG", cfg_path.as_os_str());

        // Server taken from the active context: the context's bundle applies.
        let (server, _ns, ca_bundle) = resolve_cluster_target(None, None).expect("no server flag");
        assert_eq!(server, "https://ctx.example.com");
        assert_eq!(ca_bundle.as_deref(), Some("/path/to/bundle.pem"));

        // Server overridden on the command line: the bundle must be dropped.
        let (server, _ns, ca_bundle) =
            resolve_cluster_target(Some("https://other.example.com"), None).expect("server flag");
        std::env::remove_var("KUBEADP_CLI_CONFIG");
        assert_eq!(server, "https://other.example.com");
        assert_eq!(ca_bundle, None);
    }

    /// An https target with no CA bundle of its own falls back to the
    /// operator-injected CA file (KUBEADP_SERVER_CA_FILE), regardless of
    /// whether the server came from the context or from --server/KUBEADP_SERVER.
    #[test]
    fn https_server_falls_back_to_operator_ca_file() {
        let _guard = crate::test_env_lock();
        std::env::set_var("KUBEADP_SERVER_CA_FILE", "/etc/kubeadp/server-ca/ca.crt");

        // From the active context (which has no CA of its own).
        std::env::remove_var("KUBEADP_CLI_CONFIG");
        std::fs::write(
            std::env::temp_dir().join("kubeadp-cli-ca-test.toml"),
            "current_context = \"prod\"\n\n[contexts.prod]\nserver = \"https://ctx.example.com\"\nnamespace = \"default\"\n",
        )
        .unwrap();
        std::env::set_var(
            "KUBEADP_CLI_CONFIG",
            std::env::temp_dir().join("kubeadp-cli-ca-test.toml"),
        );
        let (_s, _ns, ca_bundle) = resolve_cluster_target(None, None).expect("no server flag");
        assert_eq!(ca_bundle.as_deref(), Some("/etc/kubeadp/server-ca/ca.crt"));

        // Overridden on the command line, still https.
        let (_s, _ns, ca_bundle) =
            resolve_cluster_target(Some("https://other.example.com"), None).expect("server flag");
        assert_eq!(ca_bundle.as_deref(), Some("/etc/kubeadp/server-ca/ca.crt"));

        // A plain-http target never uses a CA file.
        let (_s, _ns, ca_bundle) =
            resolve_cluster_target(Some("http://other.example.com"), None).expect("server flag");
        assert_eq!(ca_bundle, None);

        std::env::remove_var("KUBEADP_CLI_CONFIG");
        std::env::remove_var("KUBEADP_SERVER_CA_FILE");
        std::fs::remove_file(std::env::temp_dir().join("kubeadp-cli-ca-test.toml")).ok();
    }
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
            println!(
                "{}",
                crate::cli::cluster::render_list_value(&val, "entries", eff(output))?
            );
            Ok(())
        }
        A2aCommand::Policies { command } => match command {
            A2aPoliciesCommand::List { output } => {
                let path = format!("/api/v1/namespaces/{namespace}/a2apolicies");
                let val = client.get_json(&path)?;
                println!(
                    "{}",
                    crate::cli::cluster::render_list_value(&val, "items", eff(output))?
                );
                Ok(())
            }
            A2aPoliciesCommand::Get { name, output } => {
                let path = format!("/api/v1/namespaces/{namespace}/a2apolicies/{name}");
                let val = client.get_json(&path)?;
                println!(
                    "{}",
                    crate::cli::cluster::render_item_value(&val, eff(output))?
                );
                Ok(())
            }
            A2aPoliciesCommand::Delete { name } => {
                let path = format!("/api/v1/namespaces/{namespace}/a2apolicies/{name}");
                let _ = client.delete_json(&path)?;
                println!("a2apolicy/{name} deleted");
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
            println!(
                "{}",
                crate::cli::cluster::render_list_value(&val, "rows", output)?
            );
            Ok(())
        }
    }
}

fn build_session_share_body(
    expires_in: Option<&str>,
    allowed_ips: &[String],
    allow_typing: bool,
) -> serde_json::Value {
    let mut obj = serde_json::Map::new();
    obj.insert("enabled".to_string(), serde_json::Value::Bool(true));
    obj.insert(
        "readOnly".to_string(),
        serde_json::Value::Bool(!allow_typing),
    );
    if let Some(exp) = expires_in {
        obj.insert(
            "expiresIn".to_string(),
            serde_json::Value::String(exp.to_string()),
        );
    }
    if !allowed_ips.is_empty() {
        obj.insert(
            "allowedIPs".to_string(),
            serde_json::Value::Array(
                allowed_ips
                    .iter()
                    .map(|ip| serde_json::Value::String(ip.clone()))
                    .collect(),
            ),
        );
    }
    serde_json::Value::Object(obj)
}

fn format_session_share_text(server: &str, v: &serde_json::Value) -> String {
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
mod a2a_cli_tests {
    use super::*;

    #[test]
    fn parses_a2a_directory_policies_and_audit() {
        let dir = KubeadpCli::try_parse_from(["kubeadp-cli", "a2a", "directory"]).unwrap();
        assert!(matches!(
            dir.command,
            TopCommand::A2a {
                command: A2aCommand::Directory { .. }
            }
        ));

        let pol = KubeadpCli::try_parse_from(["kubeadp-cli", "a2a", "policies", "list"]).unwrap();
        assert!(matches!(
            pol.command,
            TopCommand::A2a {
                command: A2aCommand::Policies {
                    command: A2aPoliciesCommand::List { .. }
                }
            }
        ));

        let aud =
            KubeadpCli::try_parse_from(["kubeadp-cli", "a2a", "audit", "--limit", "50"]).unwrap();
        assert!(matches!(
            aud.command,
            TopCommand::A2a {
                command: A2aCommand::Audit { limit: 50, .. }
            }
        ));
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
        let body = operator_start_job_body("worker-a", &args, std::path::Path::new(".")).unwrap();
        assert_eq!(body["agentRef"]["name"], "worker-a");
        assert_eq!(body["project"], "my-proj");
        assert_eq!(body["description"], "do the task");
        assert_eq!(body["gitRef"], "main");
        assert_eq!(body["plan"], true);
        assert_eq!(body["model"], "m1");
        assert!(
            body.get("sandbox").is_none(),
            "unset --sandbox must not send sandbox: false"
        );
    }
}

#[cfg(test)]
mod session_share_cli_tests {
    use super::*;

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
            "--allowed-ip",
            "192.168.1.5",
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
                assert_eq!(allowed_ips, vec!["10.0.0.0/8", "192.168.1.5"]);
                assert!(allow_typing);
                assert_eq!(output, "json");
            }
            other => panic!("unexpected command: {other:?}"),
        }

        let un =
            KubeadpCli::try_parse_from(["kubeadp-cli", "session", "unshare", "sess-a"]).unwrap();
        assert!(matches!(
            un.command,
            TopCommand::Session {
                command: SessionCommand::Unshare { .. }
            }
        ));
    }

    #[test]
    fn builds_share_body_with_expiry_semantics() {
        let keep = build_session_share_body(None, &[], false);
        assert_eq!(keep["enabled"], true);
        assert_eq!(keep["readOnly"], true);
        assert!(keep.get("expiresIn").is_none());
        assert!(keep.get("allowedIPs").is_none());

        let clear = build_session_share_body(Some("0"), &["10.0.0.0/8".to_string()], true);
        assert_eq!(clear["enabled"], true);
        assert_eq!(clear["readOnly"], false);
        assert_eq!(clear["expiresIn"], "0");
        assert_eq!(clear["allowedIPs"], serde_json::json!(["10.0.0.0/8"]));
    }

    #[test]
    fn formats_share_text_output() {
        let v = serde_json::json!({
            "enabled": true,
            "active": true,
            "readOnly": true,
            "path": "/s/tok-123",
            "expiresAt": "2027-01-01T00:00:00Z",
            "allowedIPs": ["10.0.0.0/8"]
        });
        let out = format_session_share_text("https://kubeadp.example.org/", &v);
        assert!(out.contains("Link: https://kubeadp.example.org/s/tok-123"));
        assert!(out.contains("State: active"));
        assert!(out.contains("Mode: read-only"));
        assert!(out.contains("Expiry: 2027-01-01T00:00:00Z"));
        assert!(out.contains("Allowed IPs: 10.0.0.0/8"));
    }

    #[test]
    fn auth_login_verifies_with_server_and_never_stores_token() {
        use std::io::{Read, Write};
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

        // 1. OIDC refused without saving.
        let oidc_err = login_and_save_context(
            &path,
            "http://127.0.0.1:1",
            Some("oidc-ctx"),
            "agents",
            None,
            "oidc",
            None,
        )
        .unwrap_err();
        assert!(oidc_err.to_string().contains("OIDC"));
        assert!(!path.exists(), "config must not be saved on refused OIDC");

        // 2. Server 401 refused without saving.
        let (url_401, h_401) = spawn_info_server("401 Unauthorized", r#"{"error":"unauthorized"}"#);
        let err_401 = login_and_save_context(
            &path,
            &url_401,
            Some("bad"),
            "agents",
            None,
            "token",
            Some("bad-tok".into()),
        )
        .unwrap_err();
        h_401.join().unwrap();
        assert!(err_401.to_string().contains("401"));
        assert!(
            !path.exists(),
            "config must not be saved when server returns 401"
        );

        // 3. Server 200 saves context without storing the raw token.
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
            Some(secret_tok.into()),
        )
        .expect("login succeeds on 200");
        h_ok.join().unwrap();
        assert_eq!(name, "prod");
        assert_eq!(user, "alice");
        assert_eq!(mode, "token");

        let raw = std::fs::read_to_string(&path).expect("read config");
        assert!(
            !raw.contains(secret_tok),
            "config.toml must never store the token"
        );
        let cfg = CliConfig::load_from(&path).expect("load_from");
        assert_eq!(cfg.current_context.as_deref(), Some("prod"));
        let entry = cfg.contexts.get("prod").expect("prod context");
        assert_eq!(entry.server, url_ok);
        assert_eq!(entry.namespace, "agents");
        assert_eq!(entry.auth_method, AuthMethod::Token);

        let parsed = KubeadpCli::try_parse_from([
            "kubeadp-cli",
            "auth",
            "login",
            "https://kubeadp.example.org",
            "--namespace",
            "agents",
            "--token-stdin",
        ])
        .expect("parse auth login");
        assert!(matches!(
            parsed.command,
            TopCommand::Auth {
                command: AuthSubcommand::Login { .. }
            }
        ));

        let _ = std::fs::remove_dir_all(&dir);
    }
}
