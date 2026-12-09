#include "instance_lock.h"

#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/file.h>
#include <sys/stat.h>
#include <unistd.h>

#ifdef __linux__
static int lock_call(int fd, int how) { return flock(fd, how) ? -errno : 0; }
#else
/* FreeBSD amd64 syscall 131 is present in the patched Go runtime's syscall
 * table. Use the same kernel entry without depending on a libc flock symbol. */
static int lock_call(int fd, int how) {
  long n = 131;
  unsigned char failed;
  __asm__ volatile("syscall; setc %1" : "+a"(n), "=q"(failed) : "D"((long)fd), "S"((long)how), "d"(0L) : "rcx", "r11", "memory");
  return failed ? -(int)n : 0;
}
#endif

static void set_message(char *message, size_t size, const char *reason, int error) {
  if (error) {
    snprintf(message, size, "%s (errno %d)", reason, error);
  } else {
    snprintf(message, size, "%s", reason);
  }
}

int instance_lock_acquire(const char *path, char *message, size_t message_size) {
  int fd = open(path, O_RDWR | O_CREAT | O_NOFOLLOW, 0600);
  if (fd < 0) {
    set_message(message, message_size, "NetBird lock file could not be opened", errno);
    return -1;
  }
  struct stat st;
  if (fstat(fd, &st) || !S_ISREG(st.st_mode) || fchmod(fd, 0600)) {
    set_message(message, message_size, "NetBird lock file is unsafe", errno);
    close(fd);
    return -1;
  }
  if (fcntl(fd, F_SETFD, FD_CLOEXEC) < 0) {
    set_message(message, message_size, "NetBird lock descriptor could not be secured", errno);
    close(fd);
    return -1;
  }
  int err = lock_call(fd, LOCK_EX | LOCK_NB);
  if (err == -EWOULDBLOCK) {
    char pid[32] = {0};
    lseek(fd, 0, SEEK_SET);
    ssize_t n = read(fd, pid, sizeof(pid) - 1);
    long owner = n > 0 ? strtol(pid, 0, 10) : 0;
    if (owner > 0) {
      snprintf(message, message_size, "NetBird is already running (PID: %ld)", owner);
    } else {
      set_message(message, message_size, "NetBird is already running", 0);
    }
    close(fd);
    return -2;
  }
  if (err) {
    set_message(message, message_size, "NetBird file locking is unavailable", -err);
    close(fd);
    return -1;
  }

  /* A second independent open must fail to take the lock. This checks the
   * actual filesystem and syscall on every launch, including after reboot. */
  int probe = open(path, O_RDWR | O_NOFOLLOW);
  if (probe < 0) {
    set_message(message, message_size, "NetBird lock verification open failed", errno);
    close(fd);
    return -1;
  }
  int probe_err = lock_call(probe, LOCK_EX | LOCK_NB);
  if (probe_err != -EWOULDBLOCK) {
    if (!probe_err) lock_call(probe, LOCK_UN);
    set_message(message, message_size, "NetBird filesystem does not enforce exclusive locks", -probe_err);
    close(probe);
    close(fd);
    return -1;
  }
  close(probe);

  char pid[32];
  int n = snprintf(pid, sizeof(pid), "%ld\n", (long)getpid());
  if (ftruncate(fd, 0) || lseek(fd, 0, SEEK_SET) < 0 || write(fd, pid, (size_t)n) != n) {
    set_message(message, message_size, "NetBird lock owner could not be recorded", errno);
    close(fd);
    return -1;
  }
  snprintf(message, message_size, "NetBird lock acquired (PID: %ld)", (long)getpid());
  return fd;
}
