/* PS5 payload entry point: prepare the process, then hand control to the
 * embedded Go program. Build with -DGO_IMAGE="path/to/program.bin". */

#include <stdint.h>
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <signal.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#include <sys/mman.h>
#include <sys/stat.h>

#include <ps5/kernel.h>

#include "goload.h"
#include "instance_lock.h"
#include "report.h"
#include "notify.h"

#ifndef GO_IMAGE
#error "GO_IMAGE must name the Go binary to embed"
#endif

/* How many OS threads may run Go code at once. The console has 16 logical
 * cores, but this is a background service and games need them more. */
#ifndef GO_MAXPROCS
#define GO_MAXPROCS "4"
#endif

/* The name payload managers show for this process (ELF loaders name every
 * payload "payload.elf"). The build passes the payload's file name. */
#ifndef PROCESS_NAME
#define PROCESS_NAME "netbird-ps5.elf"
#endif

int sceKernelSetProcessName(const char *name);

extern const uint8_t go_image[];
extern const uint8_t go_image_end[];

__asm__(".section .rodata\n"
        ".balign 0x4000\n"
        ".global go_image\n"
        "go_image:\n"
        ".incbin \"" GO_IMAGE "\"\n"
        ".global go_image_end\n"
        "go_image_end:\n"
        ".text\n");

#define SYS_rtprio_thread 466
#define RTP_LOOKUP 0
#define RTP_SET 1
#define RTP_PRIO_REALTIME 2 /* round-robin */
#define RTP_PRIO_NORMAL 3   /* time-sharing */
#define PS5_PRIO_DEFAULT 700
#define PS5_PRIO_LOWEST 767

struct rtprio {
  unsigned short type;
  unsigned short prio;
};

static long
raw_syscall3(long n, long a, long b, long c) {
  unsigned char failed;
  __asm__ volatile("syscall; setc %1" : "+a"(n), "=q"(failed) : "D"(a), "S"(b), "d"(c) : "rcx", "r11", "memory");
  return failed ? -n : n;
}

/* Always switch from the loader's FIFO class to the lowest time-sharing
 * priority before starting Go threads. There is no high-priority override. */
static int
leave_realtime_class(void) {
  static const struct rtprio choices[] = {
      {RTP_PRIO_NORMAL, PS5_PRIO_LOWEST},
      {RTP_PRIO_REALTIME, PS5_PRIO_LOWEST},
  };
  struct rtprio before = {0}, after = {0};
  int ok = 0;

  raw_syscall3(SYS_rtprio_thread, RTP_LOOKUP, 0, (long)&before);
  for (size_t i = 0; i < sizeof(choices) / sizeof(choices[0]) && !ok; i++) {
    struct rtprio want = choices[i];
    raw_syscall3(SYS_rtprio_thread, RTP_SET, 0, (long)&want);
    raw_syscall3(SYS_rtprio_thread, RTP_LOOKUP, 0, (long)&after);
    ok = after.type == choices[i].type && after.prio == choices[i].prio;
  }
#ifdef GOLOAD_DEBUG
  fprintf(stderr, "launcher: scheduling class %u/%u -> %u/%u\n", before.type, before.prio, after.type, after.prio);
#else
  (void)before;
#endif
  return ok ? 0 : -1;
}

#ifdef GOLOAD_WATCHDOG
#include <pthread.h>

static int watchdog_read_fd = -1;

/* The Go program disarms this after its first bounded startup attempt.
 * A stuck startup remains bounded; a healthy service can then run forever. */
static void *
watchdog_main(void *arg) {
  (void)arg;
  for (unsigned i = 0; i < GOLOAD_WATCHDOG; i++) {
    char byte;
    if (read(watchdog_read_fd, &byte, 1) == 1) {
      char msg[96];
      int n = snprintf(msg, sizeof(msg), "launcher: startup watchdog disarmed pid=%d\n", (int)getpid());
      write(2, msg, (size_t)n);
      close(watchdog_read_fd);
      return 0;
    }
    sleep(1);
  }
  char msg[112];
  int n = snprintf(msg, sizeof(msg), "launcher: startup watchdog expired pid=%d; sending SIGKILL\n", (int)getpid());
  write(2, msg, (size_t)n);
  kill(getpid(), SIGKILL);
  return 0;
}

static int
start_watchdog(int *write_fd) {
  sigset_t all, old;
  pthread_t thread;
  int pipefd[2];

  if (pipe(pipefd)) return -1;
  if (fcntl(pipefd[0], F_SETFL, O_NONBLOCK) < 0) {
    close(pipefd[0]); close(pipefd[1]); return -1;
  }
  watchdog_read_fd = pipefd[0];

  /* The thread must never run a Go signal handler, so it starts with every
   * signal blocked. */
  sigfillset(&all);
  if (pthread_sigmask(SIG_SETMASK, &all, &old)) {
    close(pipefd[0]); close(pipefd[1]);
    return -1;
  }
  int err = pthread_create(&thread, 0, watchdog_main, 0);
  pthread_sigmask(SIG_SETMASK, &old, 0);
  if (err) {
    close(pipefd[0]); close(pipefd[1]);
    return -1;
  }
  pthread_detach(thread);
  *write_fd = pipefd[1];
  return 0;
}
#endif

static void log_descriptor_identity(const char *label, int fd) {
  struct stat st;
  if (fd < 0 || fstat(fd, &st)) {
    report_log("launcher: fd_identity label=%s fd=%d unavailable errno=%d", label, fd, errno);
    return;
  }
  report_log("launcher: fd_identity label=%s fd=%d type=%#o dev=%llu ino=%llu", label, fd,
             (unsigned)(st.st_mode & S_IFMT), (unsigned long long)st.st_dev, (unsigned long long)st.st_ino);
}

int
main(int argc, char **argv) {
  struct timespec launch_time = {0};
  (void)clock_gettime(CLOCK_MONOTONIC, &launch_time);
  pid_t pid = getpid();
  intptr_t rootvnode;
  unsigned firmware = kernel_get_fw_version();
  char firmware_env[32];
  char watchdog_env[32] = "";
  char sender_env[32] = "";
  char lock_env[32];
  char launch_env[64];
  int watchdog_fd = -1;
  int sender_fd = -1;
  char lock_message[160];

  sceKernelSetProcessName(PROCESS_NAME);
  signal(SIGPIPE, SIG_IGN);

  /* Run as root outside the sandbox so /data and the network are reachable. */
  if ((rootvnode = kernel_get_root_vnode())) {
    kernel_set_proc_rootdir(pid, rootvnode);
    kernel_set_proc_jaildir(pid, 0);
  }
  kernel_set_ucred_uid(pid, 0);
  kernel_set_ucred_ruid(pid, 0);
  kernel_set_ucred_svuid(pid, 0);
  kernel_set_ucred_rgid(pid, 0);
  kernel_set_ucred_svgid(pid, 0);

  report_begin();
  unsigned long long launch_ns = (unsigned long long)launch_time.tv_sec * 1000000000ULL + (unsigned long long)launch_time.tv_nsec;
  snprintf(launch_env, sizeof(launch_env), "PS5_LAUNCH_MONO_NS=%llu", launch_ns);
  report_log("launcher: stage=native_entry pid=%d mono_ns=%llu", (int)pid, launch_ns);

  if (leave_realtime_class()) {
    /* Without this a runaway goroutine could hang the console, so do not
     * take the chance. */
    report_fail("launcher: could not lower the scheduling priority; not starting, "
                "because a busy daemon could then freeze the console");
    return 1;
  }

  mkdir("/data/netbird", 0700);
  int lock_fd = instance_lock_acquire("/data/netbird/netbird.lock", lock_message, sizeof(lock_message));
  if (lock_fd < 0) {
    if (lock_fd == -2) {
      report_log("%s", lock_message);
      ps5_notify("duplicate", "NetBird is already running");
    } else {
      report_fail("%s", lock_message);
    }
    return 1;
  }
  report_rotate_if_needed();
  report_log("%s fd=%d", lock_message, lock_fd);
  report_log("launcher: stage=lock_acquired pid=%d", (int)pid);
  snprintf(lock_env, sizeof(lock_env), "PS5_LOCK_FD=%d", lock_fd);

#ifdef GOLOAD_WATCHDOG
  if (start_watchdog(&watchdog_fd)) {
    report_fail("launcher: could not start watchdog; not starting Go");
    return 1;
  }
  snprintf(watchdog_env, sizeof(watchdog_env), "PS5_WATCHDOG_FD=%d", watchdog_fd);
  report_log("launcher: startup watchdog armed pid=%d read_fd=%d write_fd=%d timeout=%d", (int)pid,
             watchdog_read_fd, watchdog_fd, GOLOAD_WATCHDOG);
#endif

  ps5_notify("startup", "NetBird — Starting...");

  mkdir("/data/netbird/tmp", 0700);

  /* The SDK API already used by report_begin supplies the actual console
   * firmware. Leave the field absent if it cannot be read. */
  if (firmware) {
    snprintf(firmware_env, sizeof(firmware_env), "PS5_FIRMWARE=%x.%02x", firmware >> 24, (firmware >> 16) & 0xff);
  } else {
    firmware_env[0] = '\0';
  }

  int sender_err = report_prepare_sender(&sender_fd);
  if (sender_err) {
    report_fail("launcher: sender/log setup failed pid=%d errno=%d", (int)pid, -sender_err);
    if (watchdog_fd >= 0) close(watchdog_fd);
    close(lock_fd);
    return 1;
  }
  if (sender_fd >= 0) snprintf(sender_env, sizeof(sender_env), "PS5_SENDER_FD=%d", sender_fd);
  report_log("launcher: stdio prepared pid=%d sender_fd=%d lock_fd=%d", (int)pid, sender_fd, lock_fd);
  log_descriptor_identity("stdin", 0);
  log_descriptor_identity("stdout_log", 1);
  log_descriptor_identity("stderr_sender", 2);
  log_descriptor_identity("saved_sender", sender_fd);
  log_descriptor_identity("lock", lock_fd);
  if (watchdog_fd >= 0) log_descriptor_identity("watchdog_write", watchdog_fd);

  char *envp[] = {
      "HOME=/data/netbird",
      "TMPDIR=/data/netbird/tmp",
      "GOMAXPROCS=" GO_MAXPROCS,
#ifdef GO_DEBUG
      "GODEBUG=" GO_DEBUG,
#endif
      "PS5=1",
      firmware_env,
      watchdog_env,
      sender_env,
      lock_env,
      launch_env,
      "GOTRACEBACK=all",
      0,
  };

  int result = goload_run(go_image, (size_t)(go_image_end - go_image), argv, envp);
  report_log("launcher: Go image returned pid=%d result=%d; closing lock fd=%d", (int)pid, result, lock_fd);
  if (sender_fd >= 0) close(sender_fd);
  if (watchdog_fd >= 0) close(watchdog_fd);
  close(lock_fd);
  return result;
}
