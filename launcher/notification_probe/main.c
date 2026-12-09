/* Optional PS5 notification probe; request layout follows the GPL-3.0
 * ps5-tailscale launcher and Go console. See launcher/netbird/LICENSE.upstream. */
#include <errno.h>
#include <fcntl.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

#include <ps5/kernel.h>

typedef struct {
  char unused[45];
  char message[3075];
} notify_request_t;

int sceKernelSendNotificationRequest(int, notify_request_t *, size_t, int);

int main(void) {
  pid_t pid = getpid();
  intptr_t rootvnode = kernel_get_root_vnode();
  if (rootvnode) {
    kernel_set_proc_rootdir(pid, rootvnode);
    kernel_set_proc_jaildir(pid, 0);
  }
  kernel_set_ucred_uid(pid, 0);
  kernel_set_ucred_ruid(pid, 0);
  kernel_set_ucred_svuid(pid, 0);
  kernel_set_ucred_rgid(pid, 0);
  kernel_set_ucred_svgid(pid, 0);

  notify_request_t req = {0};
  const char *message = "NetBird notification probe (native API)";
  memcpy(req.message, message, strlen(message));
  errno = 0;
  int rc = sceKernelSendNotificationRequest(0, &req, sizeof(req), 0);
  int saved_errno = errno;
  fprintf(stderr, "notification probe: pid=%d SDK rc=%d rc_hex=%#x errno=%d\n", (int)pid, rc, (unsigned)rc, saved_errno);

  unsigned char device_req[0xC30] = {0};
  const char *device_message = "NetBird notification probe (device)";
  memcpy(device_req + 0x2D, device_message, strlen(device_message));
  errno = 0;
  int fd = open("/dev/notification0", O_WRONLY | O_NONBLOCK);
  if (fd < 0) {
    fprintf(stderr, "notification probe: device open failed errno=%d\n", errno);
    return 1;
  }
  errno = 0;
  ssize_t n = write(fd, device_req, sizeof(device_req));
  saved_errno = errno;
  fprintf(stderr, "notification probe: device write=%zd expected=%zu errno=%d\n", n, sizeof(device_req), saved_errno);
  close(fd);
  return rc == 0 && n == (ssize_t)sizeof(device_req) ? 0 : 1;
}
