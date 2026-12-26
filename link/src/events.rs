use tokio::sync::mpsc;
use tokio_util::sync::CancellationToken;

/// Event delivery for a host or device. Use [Events::channel] for a bounded queue.
/// A caller supplying its own unbounded sender must keep up with the event stream.
pub struct Events<T>(Sink<T>);

enum Sink<T> {
    Bounded(std::sync::Mutex<Option<mpsc::Sender<T>>>, CancellationToken),
    Unbounded(mpsc::UnboundedSender<T>),
}

impl<T> From<mpsc::UnboundedSender<T>> for Events<T> {
    fn from(sender: mpsc::UnboundedSender<T>) -> Self {
        Self(Sink::Unbounded(sender))
    }
}

impl<T> Events<T> {
    /// If the reader falls behind, the channel closes after delivering its backlog.
    /// Stop the link in that case: later events may have been missed.
    pub fn channel(capacity: usize) -> (Self, mpsc::Receiver<T>) {
        let (sender, receiver) = mpsc::channel(capacity);
        (Self(Sink::Bounded(std::sync::Mutex::new(Some(sender)), CancellationToken::new())), receiver)
    }

    pub(crate) async fn failed(&self) {
        match &self.0 {
            Sink::Unbounded(_) => std::future::pending().await,
            Sink::Bounded(_, failed) => failed.cancelled().await,
        }
    }

    pub(crate) fn send(&self, event: T) {
        match &self.0 {
            Sink::Unbounded(sender) => {
                let _ = sender.send(event);
            }
            Sink::Bounded(sender, failed) => {
                let mut sender = sender.lock().unwrap();
                if sender.as_ref().is_some_and(|s| s.try_send(event).is_err()) {
                    sender.take();
                    failed.cancel();
                }
            }
        }
    }
}
