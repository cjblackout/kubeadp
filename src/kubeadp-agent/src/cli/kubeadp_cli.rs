//! Nested sub-menu CLI surface for `kubeadp-cli` (Phase C1).
//!
//! Exposes all former `agent-run` verbs under nested sub-menus (`job`, `quota`,
//! `worker`) and delegates directly to `crate::cli::Cli` / `crate::cli::client::dispatch`
//! without duplicating command logic.

use clap::{Args, Parser, Subcommand};

use crate::cli::cluster::{ClusterClient, OutputFormat, ResourceKind};
use crate::cli::config::{AuthMethod, CliConfig, ContextEntry};
use crate::cli::{
    auth, client, config, AuthArgs, CatArgs, CleanArgs, Cli, Commands, CommitArgs, DiffArgs,
    DiscardArgs, ExportArgs, FilesArgs, GcArgs, GlobalOpts, InfoArgs, InitArgs, JobIdArg,
    JobsetEndArgs, ListArgs, MessageArgs, ModelsArgs, PauseArgs, ProjectsArgs, QuotaArgs,
    RemoteControlArgs, RepairArgs, ResultArgs, RetryArgs, RevertArgs, ReviewArgs, StartArgs,
    TailOpts, WaitArgs, WatchOpts,
};

/// The calendar version reported by `kubeadp-cli --version`: baked in from the
/// `KUBEADP_CLI_VERSION` environment variable at build time (release builds and
/// the kubeadp-agent image pass the computed release version), `dev` otherwise.
const fn cli_version() -> &'static str {
    match option_env!("KUBEADP_CLI_VERSION") {
        Some(v) if !v.is_empty() => v,
        _ => "dev",
    }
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
    /// Enable share link for an agent
    Share { name: String },
    /// Disable share link for an agent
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
    /// Start a session
    Start { name: String },
    /// Stop a session
    Stop { name: String },
    /// Restart a session
    Restart { name: String },
    /// Print session logs
    Logs { name: String },
    /// Attach to a session's terminal
    Attach { name: String },
}

#[derive(Debug, Subcommand)]
pub enum TeamCommand {
    /// List teams in the namespace
    Ls,
    /// Describe a team
    Describe { group: String },
}

#[derive(Debug, Subcommand)]
pub enum AuthSubcommand {
    /// OIDC device-code login (stub)
    Login,
    /// Show resolved credential status
    Status,
    /// Show resolved credential source (token is redacted)
    Token,
    /// Show current principal (stub)
    Whoami,
}

#[derive(Debug, Subcommand)]
#[allow(clippy::large_enum_variant)]
pub enum JobCommand {
    /// Launch a new antigravity agent job in an isolated git worktree
    Start(StartArgs),
    /// Check status of a job
    Status(JobIdArg),
    /// Print captured log for a job
    Log(JobIdArg),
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
    /// Re-launch antigravity in the same worktree continuing previous conversation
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
    /// Show the antigravity quota
    Show(QuotaArgs),
    /// Refresh an agent's quota via the operator
    Refresh { agent: String },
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
    /// List the models antigravity can use
    Models(ModelsArgs),
    /// Repair a job's orphaned git worktree
    Repair(RepairArgs),
    /// Garbage collect terminal jobs older than configured age
    Gc(GcArgs),
    /// Manage worker authentication
    Auth(AuthArgs),
    /// Manage worker remote control
    RemoteControl(RemoteControlArgs),
    /// End a jobset
    Jobset(JobsetEndArgs),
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
                WorkerCommand::Jobset(a) => Commands::Jobset(a),
            },
            TopCommand::Get(_)
            | TopCommand::Describe(_)
            | TopCommand::List(_)
            | TopCommand::Config { .. }
            | TopCommand::Auth { .. }
            | TopCommand::Agent { .. }
            | TopCommand::Cronjob { .. }
            | TopCommand::Session { .. }
            | TopCommand::Team { .. } => {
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
        match self.command {
            TopCommand::Config { command } => run_config_command(command),
            TopCommand::Auth { command } => run_auth_command(command, self.token.as_deref()),
            TopCommand::Get(args) => {
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok);
                let kind = ResourceKind::parse(&args.resource)?;
                crate::cli::cluster::run_get(
                    &client,
                    kind,
                    args.name.as_deref(),
                    &ns,
                    args.all_namespaces,
                    args.output,
                    args.watch,
                )
            }
            TopCommand::Describe(args) => {
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok);
                let kind = ResourceKind::parse(&args.resource)?;
                crate::cli::cluster::run_get(
                    &client,
                    kind,
                    Some(&args.name),
                    &ns,
                    false,
                    args.output,
                    false,
                )
            }
            TopCommand::List(args) => {
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok);
                let kind = ResourceKind::parse(&args.resource)?;
                crate::cli::cluster::run_get(
                    &client,
                    kind,
                    None,
                    &ns,
                    args.all_namespaces,
                    args.output,
                    false,
                )
            }
            TopCommand::Agent { command } => {
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(&server, tok.clone());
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
                    AgentCommand::Share { name } => {
                        let v = client.post_json(
                            &format!("/api/v1/namespaces/{}/agents/{}/share", ns, name),
                            None,
                        )?;
                        println!("{}", serde_json::to_string_pretty(&v)?);
                    }
                    AgentCommand::Unshare { name } => {
                        let v = client.delete_json(&format!(
                            "/api/v1/namespaces/{}/agents/{}/share",
                            ns, name
                        ))?;
                        println!("{}", serde_json::to_string_pretty(&v)?);
                    }
                    AgentCommand::QuotaRefresh { name } => {
                        let v = client.post_json(
                            &format!("/api/v1/namespaces/{}/agents/{}/quota/refresh", ns, name),
                            None,
                        )?;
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
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok);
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
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(&server, tok.clone());
                match command {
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
                }
                Ok(())
            }
            TopCommand::Team { command } => {
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok);
                match command {
                    TeamCommand::Ls => crate::cli::cluster::run_get(
                        &client,
                        ResourceKind::Teams,
                        None,
                        &ns,
                        false,
                        OutputFormat::Table,
                        false,
                    ),
                    TeamCommand::Describe { group } => crate::cli::cluster::run_get(
                        &client,
                        ResourceKind::Teams,
                        Some(&group),
                        &ns,
                        false,
                        OutputFormat::Yaml,
                        false,
                    ),
                }
            }
            TopCommand::Quota {
                command: QuotaCommand::Refresh { agent },
            } => {
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok);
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
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok);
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
                let (server, ns) =
                    resolve_cluster_target(self.server.as_deref(), self.namespace.as_deref())?;
                let agent_name = self.agent.as_deref().ok_or_else(|| {
                    anyhow::anyhow!(
                        "--agent <NAME> is required when proxying worker-plane commands through the operator (or pass --remote <URL> for break-glass direct access)"
                    )
                })?;
                let tok = auth::resolve_bearer_token(self.token.as_deref())?.map(|r| r.token);
                let client = ClusterClient::new(server, tok);
                dispatch_worker_via_operator(&client, &ns, agent_name, self.command)
            }
        }
    }
}

fn resolve_cluster_target(
    flag_server: Option<&str>,
    flag_namespace: Option<&str>,
) -> anyhow::Result<(String, String)> {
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

    Ok((server, namespace))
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

fn run_auth_command(cmd: AuthSubcommand, flag_token: Option<&str>) -> anyhow::Result<()> {
    match cmd {
        AuthSubcommand::Login => Err(anyhow::anyhow!("not implemented")),
        AuthSubcommand::Whoami => Err(anyhow::anyhow!("not implemented")),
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
            WorkerCommand::Gc(_) => {
                let v = client.post_json(&format!("{}/gc", base), None)?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            WorkerCommand::Init(_) => {
                let v = client.post_json(&format!("{}/init", base), None)?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            WorkerCommand::Repair(_) => {
                let v = client.post_json(&format!("{}/jobs/repair", base), None)?;
                println!("{}", serde_json::to_string_pretty(&v)?);
            }
            WorkerCommand::Auth(_) | WorkerCommand::RemoteControl(_) | WorkerCommand::Jobset(_) => {
                return Err(anyhow::anyhow!(
                    "use --remote <URL> for interactive worker auth/remote-control/jobset commands"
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
                let body = crate::cli::client::start_body(&args, &cwd)?;
                let v = client.post_json(&format!("{}/jobs", base), Some(&body))?;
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
}
