#pragma once

/* Best-effort PS5 pop-ups. The config flag defaults to enabled. */
int ps5_notifications_enabled(void);
void ps5_notify(const char *event, const char *message);
