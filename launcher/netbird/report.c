/* The launcher's log and its way of telling the user that a start failed. */

#include <fcntl.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#include <sys/stat.h>

#include <ps5/kernel.h>

#include "report.h"

#define DATA_DIR "/data/netbird"
#define LOG_MAX_SIZE (1024 * 1024)

static int
log_open(void) {
  mkdir(DATA_DIR, 0700);
  return open(LAUNCHER_LOG, O_WRONLY | O_CREAT | O_APPEND, 0600);
}

/* Only the lock owner rotates the launcher log. A duplicate must never
 * truncate a live service's diagnostics. */
void report_rotate_if_needed(void) {
  struct stat st;
  if (!stat(LAUNCHER_LOG, &st) && st.st_size > LOG_MAX_SIZE) {
    rename(LAUNCHER_LOG, LAUNCHER_LOG ".1");
  }
}

static void
log_line(const char *line) {
  char stamp[32] = "";
  time_t now = time(0);
  struct tm tm;
  int fd = log_open();

  if (fd < 0) {
    return;
  }
  if (gmtime_r(&now, &tm)) {
    strftime(stamp, sizeof(stamp), "%Y-%m-%d %H:%M:%S UTC ", &tm);
  }
  write(fd, stamp, strlen(stamp));
  write(fd, line, strlen(line));
  write(fd, "\n", 1);
  close(fd);
}

void
report_begin(void) {
  char line[128];
  unsigned fw = kernel_get_fw_version();

  snprintf(line, sizeof(line), "launcher: starting, firmware %x.%02x, pid %d", fw >> 24, (fw >> 16) & 0xff,
           (int)getpid());
  log_line(line);
}

void
report_log(const char *fmt, ...) {
  char line[512];
  va_list ap;

  va_start(ap, fmt);
  vsnprintf(line, sizeof(line), fmt, ap);
  va_end(ap);
  fprintf(stderr, "%s\n", line);
  log_line(line);
}

void
report_fail(const char *fmt, ...) {
  char line[512];
  va_list ap;

  va_start(ap, fmt);
  vsnprintf(line, sizeof(line), fmt, ap);
  va_end(ap);
  fprintf(stderr, "%s\n", line);
  log_line(line);


}

void
report_capture_stderr(void) {
  int fd = log_open();

  if (fd < 0) {
    return;
  }
  fflush(stderr);
  dup2(fd, 2);
  close(fd);
}
