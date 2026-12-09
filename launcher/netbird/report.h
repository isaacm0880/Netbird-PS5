#pragma once

/* Where the launcher records what it did. A payload manager does not show
 * what a payload prints, so this file is how a start that went wrong can be
 * looked into afterwards. */
#define LAUNCHER_LOG "/data/netbird/launcher.log"

/* Starts a new entry in the launcher log. */
void report_begin(void);

/* Rotate the log after acquiring the instance lock. */
void report_rotate_if_needed(void);

/* Writes a line to the launcher log and to whoever sent the payload. */
void report_log(const char *fmt, ...) __attribute__((format(printf, 1, 2)));

/* Like report_log, but marks a startup failure. */
void report_fail(const char *fmt, ...) __attribute__((format(printf, 1, 2)));

/* Keep a separate descriptor to the payload sender, then point stdout at the
 * launcher log. Go can report through the saved descriptor without EPIPE on
 * standard fd 1 killing the process. */
int report_prepare_sender(int *sender_fd);

/* Point stderr at the launcher log; fail before entering Go if unavailable. */
int report_capture_stderr(void);
