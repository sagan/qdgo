# Scheduling, Queue Concurrency & Operations

## 1. Cron Scheduler & Retries

- **Cron Expressions**: 5-field cron powered by `robfig/cron`, extended with **OpenBSD** (`~`, `A~B`) and **Jenkins** (`H`, `H(A-B)`) randomized tokens (default: `~ 8 * * *`, i.e., a random minute during the 08:xx hour).
- **Timezone**: Uses the host/container timezone (set `TZ`, e.g. `TZ=Asia/Shanghai`, in Docker). The active scheduler timezone is displayed in **Settings**.
- **Automatic Reload & Cancellation**: Creating, updating, or deleting a task automatically reloads its schedule. Disabling or deleting a task cancels any active run immediately.
- **Retries**: Configure `max_retries` per task (`0` = disabled, `> 0` = fixed retry count with exponential backoff from 1m up to 60m, `-1` = retry until the next scheduled cron window).

---

## 2. Global Execution Queue & Concurrency

Batch task executions triggered by cron or frontend "Run All" go through a global bounded execution queue in `Runner`. Single manual or MCP—pass task execution is always proceeded immediately.

- **Global Concurrency Limit (`max_concurrent_tasks`)**: Configurable in **Settings → General** (default: `20`, minimum: `1`).
  - Updating `max_concurrent_tasks` takes effect immediately without restarting `qdgo`.
- **Deduplication & Batch Queue**:
  - Tasks already waiting in the queue are deduplicated so the same task is not queued multiple times concurrently.
  - Batch runs (`run_tasks_batch` / UI batch trigger) enqueue selected tasks and expose live `pending` and `running` counts.

---

## 3. Saved Filters (Tasks Page)

When managing many tasks, you can save any combination of search text, tag, status, or view filters on the **Tasks** page as a **Saved Filter**:

- Click **Save Filter** on the Tasks toolbar to persist the current query string under a custom name in SQLite.
- Saved Filters appear as quick-select chips above the task list for one-click filtering, and can be deleted at any time.
- Also manageable via MCP (`list_saved_filters`, `create_saved_filter`, `delete_saved_filter`).

---

## 4. Log Retention & Database Maintenance

### Execution Logs & Automatic Pruning

- **Log Retention (`log_retention_days`)**: Configurable in **Settings → General** (default: `31` days).
  - Set to `0` or `-1` to keep logs permanently.
  - A background pruner runs on startup and every hour, deleting logs older than `log_retention_days` **along with their associated screenshot files** from `<data-dir>/screenshots/`.
  - Saving a new `log_retention_days` value in Settings also triggers an immediate prune.

### Database Stats & Vacuum

- **Settings → General** (or **About / Storage**) displays SQLite database size and table row counts, with a **Vacuum Database** action to reclaim space after clearing or pruning large numbers of logs.

---

## 5. Telegram Notifications

Configure **Telegram Bot Token**, **Chat ID**, and **Notify Mode** (`on_failure`, `always`, or `never`) in **Settings → Notifications**:

- Individual tasks can override the global mode via `notify_policy` (`inherit`, `always`, `on_failure`, `never`).
- Use **Test Telegram** in Settings (or `test_telegram` via MCP) to verify delivery.
