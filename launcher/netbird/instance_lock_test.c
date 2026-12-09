#include "instance_lock.h"

#include <fcntl.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>

static void check(int ok, const char *name) {
  if (!ok) { fprintf(stderr, "%s failed\n", name); exit(1); }
}

int main(int argc, char **argv) {
  check(argc == 2, "arguments");
  const char *path = argv[1];
  char message[160];
  int owner = instance_lock_acquire(path, message, sizeof(message));
  check(owner >= 0, "first acquire");
  pid_t child = fork();
  check(child >= 0, "fork");
  if (!child) {
    int duplicate = instance_lock_acquire(path, message, sizeof(message));
    _exit(duplicate == -2 && strstr(message, "NetBird is already running (PID:") ? 0 : 1);
  }
  int status;
  waitpid(child, &status, 0);
  check(WIFEXITED(status) && WEXITSTATUS(status) == 0, "duplicate rejection");
  close(owner);

  int stale = open(path, O_WRONLY | O_TRUNC);
  check(stale >= 0 && write(stale, "999999\n", 7) == 7, "stale PID setup");
  close(stale);
  owner = instance_lock_acquire(path, message, sizeof(message));
  check(owner >= 0, "stale lock recovery");
  close(owner);

  int gate[2];
  check(pipe(gate) == 0, "pipe");
  for (int i = 0; i < 8; i++) {
    child = fork();
    check(child >= 0, "fork racer");
    if (!child) {
      close(gate[1]);
      char byte;
      if (read(gate[0], &byte, 1) != 1) _exit(3);
      int fd = instance_lock_acquire(path, message, sizeof(message));
      if (fd >= 0) { sleep(1); close(fd); _exit(0); }
      _exit(fd == -2 ? 2 : 3);
    }
  }
  close(gate[0]);
  for (int i = 0; i < 8; i++) check(write(gate[1], "x", 1) == 1, "release racers");
  close(gate[1]);
  int winners = 0, duplicates = 0;
  for (int i = 0; i < 8; i++) {
    wait(&status);
    check(WIFEXITED(status), "racer exit");
    if (WEXITSTATUS(status) == 0) winners++;
    if (WEXITSTATUS(status) == 2) duplicates++;
  }
  check(winners == 1 && duplicates == 7, "simultaneous acquisition");
  owner = instance_lock_acquire(path, message, sizeof(message));
  check(owner >= 0, "release after process exit");
  close(owner);
  int ready[2];
  check(pipe(ready)==0,"forced termination pipe");
  child=fork();
  check(child>=0,"forced termination fork");
  if (!child) {
    close(ready[0]);
    int fd=instance_lock_acquire(path,message,sizeof(message));
    if (fd<0 || write(ready[1],"x",1)!=1) _exit(1);
    pause();
    _exit(1);
  }
  close(ready[1]);
  char ready_byte;
  check(read(ready[0],&ready_byte,1)==1,"forced termination acquired");
  close(ready[0]);
  check(kill(child,SIGKILL)==0,"forced termination signal");
  waitpid(child,&status,0);
  owner=instance_lock_acquire(path,message,sizeof(message));
  check(owner>=0,"release after forced termination");
  close(owner);
  puts("instance lock: simultaneous, duplicate, normal and forced release, stale recovery passed");
  return 0;
}
