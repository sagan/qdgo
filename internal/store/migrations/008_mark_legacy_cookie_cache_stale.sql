UPDATE tasks SET cached_cookie_stale = 1 WHERE cached_cookies_json != '';
