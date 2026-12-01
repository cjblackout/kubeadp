//! Normalised quota model, pacing math, ledger persistence, providers, and admission policy.

pub mod ledger;
pub mod model;
pub mod pacing;
pub mod policy;
pub mod providers;
pub mod tap;

pub use policy::{admit, recent_decisions, OnStale, QuotaDecision, QuotaMode, QuotaPolicyConfig};
