#pragma once

#include <stddef.h>

/* Keep the returned descriptor open for the entire process lifetime. The
 * lock file itself is never removed, since unlinking it creates a race. */
int instance_lock_acquire(const char *path, char *message, size_t message_size);
