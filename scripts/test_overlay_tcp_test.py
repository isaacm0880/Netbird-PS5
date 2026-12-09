"""Host checks for the nonblocking echo test client."""

import contextlib
import importlib.util
import io
from pathlib import Path
import socket
import threading
import time
import unittest

spec = importlib.util.spec_from_file_location("overlay_echo", Path(__file__).with_name("test-overlay-tcp.py"))
overlay_echo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(overlay_echo)


class EchoClientTests(unittest.TestCase):
    def serve(self, echo):
        listener = socket.socket()
        listener.bind(("127.0.0.1", 0))
        listener.listen()
        port = listener.getsockname()[1]

        def worker():
            with listener:
                conn, _ = listener.accept()
                with conn:
                    if not echo:
                        conn.settimeout(2)
                        try:
                            while conn.recv(65536):
                                pass
                            time.sleep(0.5)
                        except OSError:
                            pass
                        return
                    while data := conn.recv(32768):
                        conn.sendall(data)

        thread = threading.Thread(target=worker)
        thread.start()
        return port, thread

    def test_full_duplex_slow_receiver(self):
        port, thread = self.serve(True)
        with contextlib.redirect_stdout(io.StringIO()):
            overlay_echo.transfer("127.0.0.1", port, 4 << 20, 5, 30, 0.002)
        thread.join(2)
        self.assertFalse(thread.is_alive())

    def test_idle_timeout_reports_progress(self):
        port, thread = self.serve(False)
        with contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaisesRegex(TimeoutError, "sent=.*received="):
                overlay_echo.transfer("127.0.0.1", port, 1 << 20, 0.1, 1, 0)
        thread.join(2)
        self.assertFalse(thread.is_alive())


if __name__ == "__main__":
    unittest.main()
