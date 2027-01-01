//! `/healthz` and `/readyz`, answering as v2 does.
//!
//! * `/healthz` is liveness: it checks nothing outside the process, because a
//!   database outage must not be answered by restarting every instance.
//!   `200 OK`, body `OK`.
//! * `/readyz` is readiness: one database round trip at most once a second per
//!   core, two seconds to answer. `200 {"status":"ready"}`, or
//!   `503 {"status":"not ready","failed":["database"]}`.

use std::cell::Cell;
use std::rc::Rc;
use std::time::{Duration, Instant};

use dbio_postgres::kinetio::Pool;
use kinetio_http::routing::get;
use kinetio_http::{Request, Response, Router, StatusCode};

const PROBE_TIMEOUT: Duration = Duration::from_secs(2);
const CACHE_FOR: Duration = Duration::from_secs(1);

const READY: &str = "{\"status\":\"ready\"}\n";
const NOT_READY: &str = "{\"status\":\"not ready\",\"failed\":[\"database\"]}\n";

/// One core's readiness state: the last answer and when it was found.
pub(crate) struct Readiness {
    pool: Pool,
    last: Cell<Option<(Instant, bool)>>,
}

impl Readiness {
    pub(crate) fn new(pool: Pool) -> Readiness {
        Readiness {
            pool,
            last: Cell::new(None),
        }
    }

    /// Whether the database answers, from the cache when it is fresh.
    pub(crate) async fn ready(&self) -> bool {
        if let Some((at, ok)) = self.last.get()
            && at.elapsed() < CACHE_FOR
        {
            return ok;
        }
        let ok = matches!(kinetio::time::timeout(PROBE_TIMEOUT, self.probe()).await, Ok(true));
        self.last.set(Some((Instant::now(), ok)));
        ok
    }

    async fn probe(&self) -> bool {
        match self.pool.get().await {
            Ok(mut conn) => conn.batch_execute("SELECT 1").await.is_ok(),
            Err(_) => false,
        }
    }
}

/// The routes this build serves.
pub(crate) fn router(pool: Pool) -> Router {
    let readiness = Rc::new(Readiness::new(pool));
    Router::new()
        .route("/healthz", get(async |_req: Request<'_>| Response::text("OK")))
        .route(
            "/readyz",
            get(async move |_req: Request<'_>| {
                let (status, body) = if readiness.ready().await {
                    (StatusCode::OK, READY)
                } else {
                    (StatusCode::SERVICE_UNAVAILABLE, NOT_READY)
                };
                Response::json(body).status(status).header("cache-control", "no-store")
            }),
        )
}
