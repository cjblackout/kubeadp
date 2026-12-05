use kubeadp_agent::config_file::parse_config_toml;

#[test]
fn golden_worker_config_toml_parses_and_maps_all_keys() {
    let content = include_str!("golden_worker_config.toml");
    let vars = parse_config_toml("golden_worker_config.toml", content)
        .expect("golden_worker_config.toml must parse without unknown keys");

    // [common]
    assert_eq!(
        vars.get("AGENT_RUN_HTTP_PROXY").map(String::as_str),
        Some("http://proxy.example.com:8080")
    );
    assert_eq!(
        vars.get("AGENT_RUN_HTTPS_PROXY").map(String::as_str),
        Some("https://proxy.example.com:8443")
    );
    assert_eq!(
        vars.get("AGENT_RUN_NO_PROXY").map(String::as_str),
        Some("localhost,127.0.0.1,.cluster.local")
    );
    assert_eq!(
        vars.get("KUBEADP_SANDBOX_RO_PATHS").map(String::as_str),
        Some("/etc/ssl/certs:/opt/tools")
    );
    assert_eq!(
        vars.get("KUBEADP_SANDBOX_ENV_ALLOW").map(String::as_str),
        Some("CUSTOM_VAR,ANOTHER_VAR")
    );

    // [quota]
    assert_eq!(
        vars.get("KUBEADP_QUOTA_MODE").map(String::as_str),
        Some("strict")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_ACCOUNT_KEY").map(String::as_str),
        Some("team-alpha")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_FIVE_HOUR_TOKENS")
            .map(String::as_str),
        Some("500000")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_FIVE_HOUR_COST_USD")
            .map(String::as_str),
        Some("12.5")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_FIVE_HOUR_MIN_REMAINING_PERCENT")
            .map(String::as_str),
        Some("15")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_FIVE_HOUR_RESERVE_PERCENT")
            .map(String::as_str),
        Some("5")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_WEEKLY_TOKENS").map(String::as_str),
        Some("2500000")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_WEEKLY_COST_USD")
            .map(String::as_str),
        Some("100.25")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_WEEKLY_MIN_REMAINING_PERCENT")
            .map(String::as_str),
        Some("10")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_WEEKLY_RESERVE_PERCENT")
            .map(String::as_str),
        Some("2")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_WEEKLY_PACING").map(String::as_str),
        Some("true")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_MIN_REFRESH_INTERVAL_SECS")
            .map(String::as_str),
        Some("120")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_STALE_AFTER_SECS")
            .map(String::as_str),
        Some("7200")
    );
    assert_eq!(
        vars.get("KUBEADP_QUOTA_ON_STALE").map(String::as_str),
        Some("deny")
    );

    // [worker]
    assert_eq!(
        vars.get("AGENT_RUN_MAX_PARALLEL").map(String::as_str),
        Some("4")
    );
    assert_eq!(
        vars.get("AGENT_RUN_DEFAULT_ENGINE").map(String::as_str),
        Some("opencode")
    );
    assert_eq!(
        vars.get("AGENT_RUN_A2A_INBOX_TTL_SECS").map(String::as_str),
        Some("300")
    );
}
