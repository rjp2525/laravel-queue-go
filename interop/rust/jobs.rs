use std::collections::BTreeMap;

use laravel::queue::{Attempt, Queueable, job};
use laravel::redis;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

async fn record(job: &str, data: Value) -> laravel::Result<()> {
    redis::rpush("interop:native", json!({ "job": job, "data": data }).to_string()).await?;
    Ok(())
}

#[derive(Queueable)]
pub struct Simple {
    pub message: String,
    pub count: i64,
    pub flag: bool,
    pub missing: Option<String>,
}

#[job(name = "interop.Simple")]
impl Simple {
    async fn handle(self) -> laravel::Result<()> {
        record("simple", json!({ "message": self.message, "count": self.count, "flag": self.flag, "missing": self.missing })).await
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Item {
    pub sku: String,
    pub qty: i64,
}

#[derive(Queueable)]
pub struct Nested {
    pub name: String,
    pub ints: Vec<i64>,
    pub floats: Vec<f64>,
    pub tags: BTreeMap<String, String>,
    pub items: Vec<Item>,
    pub meta: Value,
}

#[job(name = "interop.Nested")]
impl Nested {
    async fn handle(self) -> laravel::Result<()> {
        record("nested", json!({ "name": self.name, "ints": self.ints, "floats": self.floats, "tags": self.tags, "items": self.items, "meta": self.meta })).await
    }
}

#[derive(Queueable)]
pub struct Flaky {
    pub key: String,
}

#[job(name = "interop.Flaky", tries = 3)]
impl Flaky {
    async fn handle(self, attempt: &Attempt) -> laravel::Result<()> {
        if attempt.number() < 2 {
            return Err(laravel::Error::msg("first attempt fails"));
        }
        record("flaky", json!({ "key": self.key, "attempts": attempt.number() })).await
    }
}

pub async fn dispatch(queue: &str) -> laravel::Result<()> {
    use laravel::prelude::*;

    Simple { message: "hello".into(), count: 42, flag: true, missing: None }.dispatch().on_queue(queue).await?;
    Simple { message: "delayed".into(), count: 7, flag: false, missing: None }.dispatch().on_queue(queue).delay(2.seconds()).await?;
    Nested {
        name: "Zoë 😀".into(),
        ints: vec![1, -2, i64::MAX, i64::MIN],
        floats: vec![0.1, 1e25, 1e-5, 3.0, -0.25],
        tags: BTreeMap::from([("a".into(), "1".into()), ("b".into(), "2".into())]),
        items: vec![Item { sku: "A-1".into(), qty: 2 }, Item { sku: "B-2".into(), qty: 0 }],
        meta: json!({ "deep": { "list": [1, "two", null, true] } }),
    }
    .dispatch()
    .on_queue(queue)
    .await?;
    Flaky { key: "flaky-1".into() }.dispatch().on_queue(queue).await?;
    Ok(())
}

pub async fn dispatch_chain(queue: &str) -> laravel::Result<()> {
    let link = |n: i64| Simple { message: format!("chain-{n}"), count: n, flag: true, missing: None };
    laravel::queue::chain(vec![link(1), link(2), link(3)]).on_queue(queue).await?;
    Ok(())
}
