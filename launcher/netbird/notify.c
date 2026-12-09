/* Notification request layout follows upstream ps5-tailscale launcher/report.c
 * (GPL-3.0; see LICENSE.upstream). Failures never affect startup. */
#include "notify.h"
#include "report.h"

#include <errno.h>
#include <fcntl.h>
#include <string.h>
#include <unistd.h>

typedef struct {
  char unused[45];
  char message[3075];
} notify_request_t;

int sceKernelSendNotificationRequest(int, notify_request_t *, size_t, int);

int ps5_notifications_enabled(void) {
  char text[16384 + 1];
  int fd = open("/data/netbird/config.json", O_RDONLY);
  if (fd < 0) return 1;
  ssize_t n = read(fd, text, sizeof(text) - 1);
  close(fd);
  if (n <= 0 || n >= (ssize_t)sizeof(text) - 1) return 1;
  text[n] = 0;
  /* The Go decoder validates this top-level option on normal startup.
   * For an early native failure, only an explicit false suppresses pop-ups. */
  const char *key = strstr(text, "\"notifications\"");
  if (!key) return 1;
  key += sizeof("\"notifications\"") - 1;
  while (*key == ' ' || *key == '\t' || *key == '\r' || *key == '\n') key++;
  if (*key++ != ':') return 1;
  while (*key == ' ' || *key == '\t' || *key == '\r' || *key == '\n') key++;
  return strncmp(key, "false", 5) != 0;
}

void ps5_notify(const char *event, const char *message) {
  int enabled = ps5_notifications_enabled();
  report_log("launcher: notification event=%s enabled=%d", event, enabled);
  if (!enabled) return;
  notify_request_t req = {0};
  size_t n = strlen(message);
  if (n >= sizeof(req.message)) n = sizeof(req.message) - 1;
  memcpy(req.message, message, n);
  errno = 0;
  int rc = sceKernelSendNotificationRequest(0, &req, sizeof(req), 0);
  int saved_errno = errno;
  report_log("launcher: notification event=%s API=sceKernelSendNotificationRequest rc=%d rc_hex=%#x errno=%d",
             event, rc, (unsigned)rc, saved_errno);
}
