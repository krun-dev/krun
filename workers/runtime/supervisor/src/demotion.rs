use std::collections::{BTreeMap, HashMap};
use std::hash::Hash;
use std::sync::Mutex;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::Duration;

use tokio::time::Instant;

use crate::count;

/// Bounded LRU map implemented without unsafe code or extra crate dependencies.
pub struct LruCache<K, V> {
    capacity: usize,
    next_seq: u64,
    entries: HashMap<K, (u64, V)>,
    order: BTreeMap<u64, K>,
}

impl<K, V> LruCache<K, V>
where
    K: Eq + Hash + Clone,
{
    pub fn new(capacity: usize) -> Self {
        assert!(capacity > 0, "LruCache capacity must be positive");
        Self {
            capacity,
            next_seq: 0,
            entries: HashMap::with_capacity(capacity.min(256)),
            order: BTreeMap::new(),
        }
    }

    pub fn len(&self) -> usize {
        self.entries.len()
    }

    pub fn get(&mut self, key: &K) -> Option<&V> {
        let seq = self.entries.get(key)?.0;
        let next = self.bump_seq();
        if let Some(owned) = self.order.remove(&seq) {
            self.order.insert(next, owned);
        }
        let entry = self.entries.get_mut(key)?;
        entry.0 = next;
        Some(&entry.1)
    }

    pub fn get_mut(&mut self, key: &K) -> Option<&mut V> {
        let seq = self.entries.get(key)?.0;
        let next = self.bump_seq();
        if let Some(owned) = self.order.remove(&seq) {
            self.order.insert(next, owned);
        }
        let entry = self.entries.get_mut(key)?;
        entry.0 = next;
        Some(&mut entry.1)
    }

    pub fn get_or_insert_with(&mut self, key: K, make: impl FnOnce() -> V) -> &mut V {
        if self.entries.contains_key(&key) {
            return self.get_mut(&key).expect("existing entry");
        }
        if self.entries.len() >= self.capacity
            && let Some((_, oldest)) = self.order.pop_first()
        {
            self.entries.remove(&oldest);
        }
        let seq = self.bump_seq();
        self.order.insert(seq, key.clone());
        &mut self.entries.entry(key).or_insert_with(|| (seq, make())).1
    }

    pub fn values(&self) -> impl Iterator<Item = &V> {
        self.entries.values().map(|(_, value)| value)
    }

    pub fn values_mut(&mut self) -> impl Iterator<Item = &mut V> {
        self.entries.values_mut().map(|(_, value)| value)
    }

    fn bump_seq(&mut self) -> u64 {
        let seq = self.next_seq;
        self.next_seq = self.next_seq.wrapping_add(1);
        seq
    }
}

#[derive(Clone, Copy)]
pub struct DemotionConfig {
    pub cpu_threshold_ms: f64,
    pub hits_threshold: usize,
    pub window: Duration,
    pub base_ttl: Duration,
    pub max_hosts: usize,
}

impl DemotionConfig {
    pub fn from_env() -> Self {
        Self {
            cpu_threshold_ms: count("POOL_AUTO_COMPUTE_CPU_MS", 50, 0, 60_000) as f64,
            hits_threshold: count("POOL_AUTO_COMPUTE_HITS", 3, 1, 100),
            window: Duration::from_millis(
                count("POOL_AUTO_COMPUTE_WINDOW_MS", 30_000, 1_000, 600_000) as u64,
            ),
            base_ttl: Duration::from_millis(
                count("POOL_AUTO_COMPUTE_TTL_MS", 300_000, 1_000, 3_600_000) as u64,
            ),
            max_hosts: count("POOL_AUTO_COMPUTE_MAX_HOSTS", 4096, 64, 100_000),
        }
    }
}

struct HostState {
    window_start: Instant,
    hits: usize,
    offenses: u32,
    demoted_until: Option<Instant>,
    last_demoted_at: Option<Instant>,
}

/// Automatically routes CPU-heavy or watchdog-blamed hosts into the Compute group
/// for a bounded TTL with exponential backoff on repeat offenses.
pub struct DemotionTracker {
    config: DemotionConfig,
    hosts: Mutex<LruCache<String, HostState>>,
    demotions_total: AtomicUsize,
}

impl DemotionTracker {
    pub fn from_env() -> Self {
        Self::new(DemotionConfig::from_env())
    }

    pub fn new(config: DemotionConfig) -> Self {
        Self {
            hosts: Mutex::new(LruCache::new(config.max_hosts)),
            config,
            demotions_total: AtomicUsize::new(0),
        }
    }

    pub fn enabled(&self) -> bool {
        self.config.cpu_threshold_ms > 0.0
    }

    pub fn is_demoted(&self, host: &str) -> bool {
        self.is_demoted_at(host, Instant::now())
    }

    pub fn is_demoted_at(&self, host: &str, now: Instant) -> bool {
        if !self.enabled() || host.is_empty() {
            return false;
        }
        let mut hosts = self.hosts.lock().unwrap();
        let Some(state) = hosts.get_mut(&host.to_owned()) else {
            return false;
        };
        if let Some(until) = state.demoted_until {
            if now < until {
                return true;
            }
            state.demoted_until = None;
        }
        false
    }

    /// Record a completed Worker invocation's CPU time in milliseconds.
    /// Returns `true` if this sample triggered a (re-)demotion to Compute.
    pub fn record_cpu(&self, host: &str, cpu_ms: f64, now: Instant) -> bool {
        if !self.enabled() || host.is_empty() || !cpu_ms.is_finite() || cpu_ms < self.config.cpu_threshold_ms {
            return false;
        }
        let mut hosts = self.hosts.lock().unwrap();
        let state = hosts.get_or_insert_with(host.to_ascii_lowercase(), || HostState {
            window_start: now,
            hits: 0,
            offenses: 0,
            demoted_until: None,
            last_demoted_at: None,
        });
        if now.saturating_duration_since(state.window_start) > self.config.window {
            state.window_start = now;
            state.hits = 0;
        }
        state.hits = state.hits.saturating_add(1);
        if state.hits >= self.config.hits_threshold {
            self.apply_demotion(state, now);
            return true;
        }
        false
    }

    /// Immediately demote hosts that were in-flight on a slot when the watchdog killed it.
    pub fn record_watchdog_blame(&self, blamed_hosts: &[String], now: Instant) {
        if !self.enabled() || blamed_hosts.is_empty() {
            return;
        }
        let mut hosts = self.hosts.lock().unwrap();
        for host in blamed_hosts {
            if host.is_empty() {
                continue;
            }
            let state = hosts.get_or_insert_with(host.to_ascii_lowercase(), || HostState {
                window_start: now,
                hits: 0,
                offenses: 0,
                demoted_until: None,
                last_demoted_at: None,
            });
            self.apply_demotion(state, now);
        }
    }

    fn apply_demotion(&self, state: &mut HostState, now: Instant) {
        let grace = self.config.base_ttl.saturating_mul(2);
        let repeat = state
            .last_demoted_at
            .is_some_and(|at| now.saturating_duration_since(at) <= grace);
        state.offenses = if repeat {
            state.offenses.saturating_add(1).min(3)
        } else {
            1
        };
        let multiplier = 1u32 << (state.offenses - 1); // 1x, 2x, 4x
        let ttl = self.config.base_ttl.saturating_mul(multiplier);
        state.demoted_until = Some(now + ttl);
        state.last_demoted_at = Some(now);
        state.hits = 0;
        state.window_start = now;
        self.demotions_total.fetch_add(1, Ordering::Relaxed);
    }

    pub fn metrics(&self, out: &mut String) {
        use std::fmt::Write as _;
        let now = Instant::now();
        let active = self
            .hosts
            .lock()
            .unwrap()
            .values()
            .filter(|state| state.demoted_until.is_some_and(|until| now < until))
            .count();
        writeln!(out, "krun_execution_auto_demoted_hosts {active}").unwrap();
        writeln!(
            out,
            "krun_execution_auto_demotions_total {}",
            self.demotions_total.load(Ordering::Relaxed)
        )
        .unwrap();
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn test_config() -> DemotionConfig {
        DemotionConfig {
            cpu_threshold_ms: 50.0,
            hits_threshold: 3,
            window: Duration::from_secs(30),
            base_ttl: Duration::from_secs(60),
            max_hosts: 64,
        }
    }

    #[test]
    fn lru_cache_evicts_least_recently_used_entry() {
        let mut cache = LruCache::new(2);
        cache.get_or_insert_with("a".to_owned(), || 1);
        cache.get_or_insert_with("b".to_owned(), || 2);
        assert_eq!(cache.get(&"a".to_owned()), Some(&1));
        cache.get_or_insert_with("c".to_owned(), || 3);
        assert_eq!(cache.len(), 2);
        assert_eq!(cache.get(&"b".to_owned()), None);
        assert_eq!(cache.get(&"a".to_owned()), Some(&1));
        assert_eq!(cache.get(&"c".to_owned()), Some(&3));
    }

    #[test]
    fn host_demotes_after_threshold_hits_and_recovers_after_ttl() {
        let tracker = DemotionTracker::new(test_config());
        let t0 = Instant::now();
        assert!(!tracker.record_cpu("heavy.example.com", 49.9, t0));
        assert!(!tracker.record_cpu("heavy.example.com", 60.0, t0));
        assert!(!tracker.record_cpu("heavy.example.com", 70.0, t0 + Duration::from_secs(5)));
        assert!(!tracker.is_demoted_at("heavy.example.com", t0 + Duration::from_secs(5)));

        assert!(tracker.record_cpu("heavy.example.com", 80.0, t0 + Duration::from_secs(10)));
        assert!(tracker.is_demoted_at("heavy.example.com", t0 + Duration::from_secs(10)));
        assert!(tracker.is_demoted_at("heavy.example.com", t0 + Duration::from_secs(69)));
        assert!(!tracker.is_demoted_at("heavy.example.com", t0 + Duration::from_secs(71)));
    }

    #[test]
    fn repeat_offense_doubles_demotion_ttl_up_to_cap() {
        let tracker = DemotionTracker::new(test_config());
        let t0 = Instant::now();
        // First offense -> 60s
        tracker.record_watchdog_blame(&["loop.example.com".to_owned()], t0);
        assert!(tracker.is_demoted_at("loop.example.com", t0 + Duration::from_secs(59)));
        assert!(!tracker.is_demoted_at("loop.example.com", t0 + Duration::from_secs(61)));

        // Repeat offense within grace window (2 * 60s = 120s) -> 120s
        let t1 = t0 + Duration::from_secs(65);
        tracker.record_watchdog_blame(&["loop.example.com".to_owned()], t1);
        assert!(tracker.is_demoted_at("loop.example.com", t1 + Duration::from_secs(119)));
        assert!(!tracker.is_demoted_at("loop.example.com", t1 + Duration::from_secs(121)));
    }

    #[test]
    fn window_expiry_resets_hit_counter() {
        let tracker = DemotionTracker::new(test_config());
        let t0 = Instant::now();
        assert!(!tracker.record_cpu("spiky.example.com", 80.0, t0));
        assert!(!tracker.record_cpu("spiky.example.com", 80.0, t0 + Duration::from_secs(1)));
        // Past 30s window, counter resets
        assert!(!tracker.record_cpu("spiky.example.com", 80.0, t0 + Duration::from_secs(35)));
        assert!(!tracker.is_demoted_at("spiky.example.com", t0 + Duration::from_secs(35)));
    }
}
