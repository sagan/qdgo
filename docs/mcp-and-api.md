# Built-in MCP Server & Authentication

`qdgo` embeds a **Streamable HTTP** [Model Context Protocol (MCP)](https://modelcontextprotocol.io/) server at `/mcp` on the main HTTP server, allowing AI assistants and external agents to inspect, configure, and run tasks directly.

---

## 1. Authentication & Tokens

`qdgo` uses two separate bearer tokens stored in SQLite:

1. **Admin Token**
   - Protects the Web UI and `/api/v1/*` endpoints.
   - If no admin token is configured on first startup, `qdgo` prints an **ephemeral admin token** to `stderr`.
   - You can set/rotate the Admin Token in **Settings → Security**, or reset it from the CLI:
     ```sh
     ./qdgo --reset-admin-token
     ```
2. **MCP Token**
   - Dedicated bearer token for `/mcp` clients (generated and rotated in **Settings → Security**).
   - Pass as `Authorization: Bearer <MCP_TOKEN>` when connecting an MCP client to `http://<host>:8171/mcp`.

---

## 2. MCP Tools Overview

The `/mcp` server exposes tools across all `qdgo` resources:

| Category               | Tools                                                                                                                                                                                             |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Tasks & Runs**       | `list_tasks`, `get_task`, `create_task`, `update_task`, `delete_task`, `run_task`, `run_tasks_batch`, `get_batch_run_status`, `batch_tasks`, `get_task_cached_cookie`, `clear_task_cached_cookie` |
| **Logs & Screenshots** | `list_task_logs`, `get_task_log`, `get_task_log_screenshot`, `clear_task_logs`                                                                                                                    |
| **Saved Filters**      | `list_saved_filters`, `create_saved_filter`, `delete_saved_filter`                                                                                                                                |
| **Templates & QD**     | `list_templates`, `create_template`, `update_template`, `delete_template`, `list_qd_repo`, `import_qd_template`                                                                                   |
| **Profiles & Envs**    | `list_tls_profiles`, `list_profiles`, `create_profile`, `update_profile`, `delete_profile`, `test_profile_proxy`, `list_envs`, `create_env`, `update_env`, `delete_env`                           |
| **Cookies**            | `list_cookie_sources`, `create_cookie_source`, `update_cookie_source`, `delete_cookie_source`, `test_cookie_source`, `inspect_cloudcookie_slots`, `list/add/update/delete/import_cookie_store_*`  |
| **Assertions**         | `list_assertions`, `create_assertion`, `update_assertion`, `delete_assertion`                                                                                                                     |
| **Settings & Runtime** | `get_settings`, `update_settings`, `test_telegram`, `test_browser_cdp`, `detect_bun`, `download_bun`, `list_ai_models`, `test_ai_model`                                                           |

`get_task_log_screenshot` returns the captured PNG image directly as an MCP image content block for multimodal inspection.
