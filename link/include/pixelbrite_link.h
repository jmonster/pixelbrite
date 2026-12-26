#pragma once

#ifdef __cplusplus
extern "C" {
#endif

/// Pixel Brite Link: a loopback port on this device that reaches a port on a computer.
///
/// Input strings must be nonnull, NUL-terminated UTF-8 and valid during the call. Pass null for
/// `error` or provide writable storage for one pointer. It is cleared on success. Free each
/// returned string, including errors, exactly once with `pixelbrite_link_string_free`.
/// Call blocking functions (join, start, stop) outside async runtimes and off the main thread.

typedef struct PixelBriteLink PixelBriteLink;

/// Events for a link arrive serially on worker threads, possibly before start returns.
/// Keep the callback and its context valid for those threads until stop returns. Return promptly.
/// `event` is borrowed JSON valid only during the call. Its `type` is one of:
///
/// - `link`: the computer's address changed. Save `link` in place of the link you have.
/// - `path`: traffic travels by `path`, `direct` or `relay`, at `address`.
/// - `left`: the connection ended. The next use of the port makes another.
/// - `not_admitted`: the host refused this device.
/// - `port_unavailable`: another program took the port while the app was suspended, and gets what is
///   sent there. The link takes the port back once it is free.
/// - `events_lost`: the callback fell behind. Forwarding stopped. Stop this link and start again.
typedef void (*PixelBriteLinkEvent)(const char *event, void *context);

/// Pass a trusted invitation. Returns null on failure or JSON on approval. The host receives
/// the device's self-reported `name`. `welcome` is
/// what the computer's program says to the device, such as a code to sign in with. `link` has the
/// device's private key, so keep it in the Keychain. Its `port` is the loopback port, which never
/// changes. The dial and request have a 15-second budget, excluding setup and cleanup.
/// Waiting for the host to answer has no deadline.
char *pixelbrite_link_join(const char *invitation, const char *name, char **error);

/// Requires a callback. Returns null on failure, including if the port is taken.
/// Any local app can connect. Authenticate the application service separately.
PixelBriteLink *pixelbrite_link_start(const char *link, PixelBriteLinkEvent on_event,
                                      void *context, char **error);

/// Call these when the system is about to suspend the app, and when it runs again. The system may
/// close the port in between, and `resume` attempts to reopen it. Call `resume` also when the
/// network changes. Neither waits. Pause records the time and leaves forwarding enabled.
void pixelbrite_link_pause(const PixelBriteLink *running);
void pixelbrite_link_resume(const PixelBriteLink *running);

/// Tells `running` the computer's present addresses and relays, from the computer's pass, in case
/// they changed while this device couldn't reach it. Another computer's pass changes nothing.
void pixelbrite_link_update(const PixelBriteLink *running, const char *pass);

/// Free the handle once. Finish all other calls using it before stop and prevent further calls.
/// No event arrives after stop returns. Never call stop from an event.
void pixelbrite_link_stop(PixelBriteLink *running);

void pixelbrite_link_string_free(char *string);

#ifdef __cplusplus
}
#endif
