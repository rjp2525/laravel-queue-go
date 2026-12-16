//! The laravel-queue (Rust port) side of the interop runs.

use std::sync::Arc;
use std::time::Duration;

use laravel_queue::php::{self, Key, ModelIdentifier, Value};
use laravel_queue::redis::{self, AsyncCommands};
use laravel_queue::{
    Encrypter, JobError, JobOptions, LaravelConfig, LaravelQueue, NativeQueue, Payload, Worker,
    WorkerOptions,
};
use serde_json::{Value as Json, json};

const REDIS: &str = "redis://127.0.0.1:6391/0";
type Result<T> = std::result::Result<T, Box<dyn std::error::Error + Send + Sync>>;

#[tokio::main]
async fn main() -> Result<()> {
    let args: Vec<String> = std::env::args().collect();
    let (mode, queue) = (args[1].as_str(), args[2].as_str());
    let client = redis::Client::open(REDIS)?;
    let encrypter = Encrypter::from_app_key(&std::env::var("APP_KEY").unwrap_or_default(), "aes-256-cbc").ok();
    match mode {
        "php-dispatch" => php_dispatch(client, queue, encrypter.expect("APP_KEY")).await,
        "php-work" => php_work(client, queue, encrypter).await,
        "native-dispatch" => native_dispatch(client, queue).await,
        "native-work" => native_work(client, queue, false).await,
        "native-work-one" => native_work(client, queue, true).await,
        _ => Err("unknown mode".into()),
    }
}

async fn record(key: &str, job: &str, data: Json) -> Result<()> {
    let mut conn = redis::Client::open(REDIS)?.get_multiplexed_async_connection().await?;
    let _: () = conn.rpush(key, json!({ "job": job, "data": data }).to_string()).await?;
    Ok(())
}

fn to_json(v: &Value) -> Json {
    match v {
        Value::Null => Json::Null,
        Value::Bool(b) => json!(b),
        Value::Int(i) => json!(i),
        Value::Float(f) => json!(f),
        Value::String(s) => json!(String::from_utf8_lossy(s)),
        Value::Array(items) if items.iter().enumerate().all(|(i, (k, _))| *k == Key::Int(i as i64)) => {
            Json::Array(items.iter().map(|(_, v)| to_json(v)).collect())
        }
        Value::Array(items) => Json::Object(
            items
                .iter()
                .map(|(k, v)| {
                    let k = match k {
                        Key::Int(i) => i.to_string(),
                        Key::String(s) => String::from_utf8_lossy(s).into_owned(),
                    };
                    (k, to_json(v))
                })
                .collect(),
        ),
        other => json!(format!("{other:?}")),
    }
}

fn str_prop(cmd: &Value, name: &str) -> Json {
    cmd.get(name).map(to_json).unwrap_or(Json::Null)
}

fn simple(message: &str, count: i64, flag: bool) -> Value {
    Value::object("App\\Jobs\\SimpleJob", [
        ("message", message.into()),
        ("count", Value::Int(count)),
        ("flag", Value::Bool(flag)),
        ("missing", Value::Null),
    ])
}

fn nested() -> Value {
    let list = |v: Vec<Value>| Value::list(v);
    Value::Array(vec![
        (Key::from("name"), "Zoë 😀".into()),
        (Key::from("nul"), Value::String(b"a\0b".to_vec())),
        (Key::from("ints"), list(vec![Value::Int(1), Value::Int(-2), Value::Int(i64::MAX), Value::Int(i64::MIN)])),
        (Key::from("floats"), list([0.1, 1e25, -0.0, 1e-5, 3.0, 0.0001, 1e17, 123.456].into_iter().map(Value::Float).collect())),
        (Key::from("bools"), list(vec![Value::Bool(true), Value::Bool(false)])),
        (Key::from("null"), Value::Null),
        (Key::Int(5), "int key".into()),
        (Key::Int(10), "numeric string key".into()),
        (Key::from("007"), "zero-padded string key".into()),
        (Key::from("deep"), Value::Array(vec![(Key::from("a"), Value::Array(vec![(Key::from("b"), Value::Array(vec![(Key::from("c"), list(vec![Value::Int(1), Value::Int(2), Value::Int(3)]))]))]))])),
        (Key::from("empty"), Value::Array(vec![])),
        (Key::from("sparse"), Value::Array(vec![(Key::Int(3), "x".into()), (Key::Int(1), "y".into())])),
    ])
}

async fn php_dispatch(client: redis::Client, queue: &str, enc: Encrypter) -> Result<()> {
    let q = LaravelQueue::connect(client, LaravelConfig::default()).await?;
    q.dispatch(queue, Payload::new(&simple("hello", 42, true))?, None).await?;
    q.dispatch(queue, Payload::new(&simple("delayed", 7, false))?, Some(Duration::from_secs(2))).await?;
    q.dispatch(queue, Payload::new(&Value::object("App\\Jobs\\NestedJob", [("payload", nested())]))?, None).await?;
    let address = Value::object("App\\Support\\Address", [
        (Key::from("city"), "Montréal".into()),
        (Key::protected("country"), "CA".into()),
        (Key::private("App\\Support\\Address", "lines"), Value::list(["1 Rue".into(), "Apt 2".into()])),
    ]);
    q.dispatch(queue, Payload::new(&Value::object("App\\Jobs\\ObjectJob", [
        (Key::from("address"), address),
        (Key::from("status"), Value::Enum { class: "App\\Enums\\Status".into(), case: "Archived".into() }),
        (Key::from("size"), Value::Enum { class: "App\\Enums\\Size".into(), case: "Large".into() }),
        (Key::protected("note"), "from constructor".into()),
        (Key::private("App\\Jobs\\ObjectJob", "ratio"), Value::Float(2.5)),
    ]))?, None).await?;
    let model = |id: Value, collection: Option<&str>| ModelIdentifier {
        class: Some("App\\Models\\User".into()),
        id,
        relations: vec![],
        connection: Some("sqlite".into()),
        collection_class: collection.map(String::from),
    }
    .to_value();
    q.dispatch(queue, Payload::new(&Value::object("App\\Jobs\\ModelJob", [
        ("user", model(Value::Int(1), None)),
        ("users", model(Value::list([Value::Int(2), Value::Int(3)]), Some("Illuminate\\Database\\Eloquent\\Collection"))),
    ]))?, None).await?;
    q.dispatch(queue, Payload::encrypted(&Value::object("App\\Jobs\\EncryptedJob", [("secret", "s3cr3t ✓".into())]), &enc)?, None).await?;
    let flaky = Payload { max_tries: Some(3), ..Payload::new(&Value::object("App\\Jobs\\FlakyJob", [("key", "flaky-1".into())]))? };
    q.dispatch(queue, flaky, None).await?;
    let Value::Object { class, mut properties } = simple("chain-1", 1, true) else { unreachable!() };
    properties.push((Key::from("chained"), Value::list([Value::String(php::serialize(&simple("chain-2", 2, true)))])));
    properties.push((Key::from("chainQueue"), queue.into()));
    q.dispatch(queue, Payload::new(&Value::Object { class, properties })?, None).await?;
    Ok(())
}

async fn php_work(client: redis::Client, queue: &str, encrypter: Option<Encrypter>) -> Result<()> {
    let q = Arc::new(LaravelQueue::connect(client, LaravelConfig::default()).await?);
    let options = WorkerOptions { queue: queue.into(), stop_when_empty: true, sleep: Duration::from_millis(100), encrypter, ..WorkerOptions::default() };
    let mut w = Worker::new(q.clone(), options);
    const KEY: &str = "laravel-database-interop:results";
    let chain_queue = q.clone();
    w.on("App\\Jobs\\SimpleJob", move |job| {
        let q = chain_queue.clone();
        async move {
            let cmd = job.command().ok_or("no command")?;
            // The port doesn't continue chains, so a handler does what CallQueuedHandler does.
            if let Some(Value::Array(chained)) = cmd.get("chained") {
                if let Some((_, Value::String(first))) = chained.first() {
                    let Value::Object { class, mut properties } = php::unserialize(first)? else { return Err("bad chain".into()) };
                    properties.retain(|(k, _)| *k != Key::from("chained"));
                    properties.push((Key::from("chained"), Value::Array(chained[1..].to_vec())));
                    let next_queue = cmd.get("chainQueue").and_then(Value::as_str).unwrap_or("default").to_string();
                    q.dispatch(&next_queue, Payload::new(&Value::Object { class, properties })?, None).await?;
                }
            }
            record(KEY, "simple", json!({ "message": str_prop(cmd, "message"), "count": str_prop(cmd, "count"), "flag": str_prop(cmd, "flag"), "missing": str_prop(cmd, "missing") })).await?;
            Ok(())
        }
    });
    w.on("App\\Jobs\\NestedJob", |job| async move {
        let payload = job.command().and_then(|c| c.get("payload")).ok_or("no payload")?;
        let serialized = String::from_utf8(php::serialize(payload))?;
        record(KEY, "nested", json!({ "payload": to_json(payload), "serialized": serialized })).await?;
        Ok(())
    });
    w.on("App\\Jobs\\ObjectJob", |job| async move {
        let cmd = job.command().ok_or("no command")?;
        let addr = cmd.get("address").ok_or("no address")?;
        let case = |name| match cmd.get(name) { Some(Value::Enum { case, .. }) => case.clone(), _ => String::new() };
        record(KEY, "object", json!({
            "address": { "city": str_prop(addr, "city"), "country": str_prop(addr, "country"), "lines": str_prop(addr, "lines") },
            "status": case("status").to_lowercase(),
            "size": case("size"),
            "note": str_prop(cmd, "note"),
            "ratio": str_prop(cmd, "ratio"),
        })).await?;
        Ok(())
    });
    w.on("App\\Jobs\\ModelJob", |job| async move {
        let cmd = job.command().ok_or("no command")?;
        let user = ModelIdentifier::from_value(cmd.get("user").ok_or("no user")?).ok_or("not a model")?;
        let users = ModelIdentifier::from_value(cmd.get("users").ok_or("no users")?).ok_or("not a model")?;
        record(KEY, "model", json!({
            "user": [user.class, to_json(&user.id)],
            "users": [users.collection_class.unwrap_or("Illuminate\\Database\\Eloquent\\Collection".into()), to_json(&users.id)],
        })).await?;
        Ok(())
    });
    w.on("App\\Jobs\\EncryptedJob", |job| async move {
        record(KEY, "encrypted", json!({ "secret": job.command().map(|c| str_prop(c, "secret")) })).await?;
        Ok(())
    });
    w.on("App\\Jobs\\FlakyJob", |job| async move {
        if job.attempts < 2 {
            return Err(JobError::Failed("first attempt fails".into()));
        }
        record(KEY, "flaky", json!({ "key": job.command().map(|c| str_prop(c, "key")), "attempts": job.attempts })).await?;
        Ok(())
    });
    w.run(std::future::pending()).await;
    Ok(())
}

async fn native_dispatch(client: redis::Client, queue: &str) -> Result<()> {
    let q = NativeQueue::connect(client, None).await?;
    q.dispatch(queue, "interop.Simple", &json!({ "message": "hello", "count": 42, "flag": true, "missing": null }), Duration::ZERO).await?;
    q.dispatch(queue, "interop.Nested", &json!({
        "name": "Zoë 😀",
        "ints": [1, -2, i64::MAX, i64::MIN],
        "floats": [0.1, 1e25, 1e-5, 3.0, -0.25],
        "tags": { "a": "1", "b": "2" },
        "items": [{ "sku": "A-1", "qty": 2 }, { "sku": "B-2", "qty": 0 }],
        "meta": { "deep": { "list": [1, "two", null, true] } },
    }), Duration::ZERO).await?;
    q.dispatch(queue, "interop.Flaky", &json!({ "key": "flaky-1" }), Duration::ZERO).await?;
    q.dispatch(queue, "interop.Simple", &json!({ "message": "delayed", "count": 7, "flag": false, "missing": null }), Duration::from_secs(2)).await?;
    Ok(())
}

async fn native_work(client: redis::Client, queue: &str, one: bool) -> Result<()> {
    let q = Arc::new(NativeQueue::connect(client, None).await?);
    let options = WorkerOptions { queue: queue.into(), sleep: Duration::from_millis(100), ..WorkerOptions::default() };
    let mut w = Worker::new(q, options);
    const KEY: &str = "interop:native";
    let done = Arc::new(tokio::sync::Notify::new());
    let ran = done.clone();
    w.on("interop.Simple", move |job| {
        let ran = ran.clone();
        async move {
            record(KEY, "simple", job.data().cloned().unwrap_or_default()).await?;
            if one {
                ran.notify_one();
            }
            Ok(())
        }
    });
    w.on("interop.Nested", |job| async move { record(KEY, "nested", job.data().cloned().unwrap_or_default()).await?; Ok(()) });
    w.on_with("interop.Flaky", JobOptions { tries: 3, ..JobOptions::default() }, |job| async move {
        if job.attempts < 2 {
            return Err(JobError::Failed("first attempt fails".into()));
        }
        record(KEY, "flaky", json!({ "key": job.data().and_then(|d| d.get("key")).cloned(), "attempts": job.attempts })).await?;
        Ok(())
    });
    w.run(async move {
        tokio::select! {
            () = done.notified() => {}
            () = tokio::time::sleep(Duration::from_secs(5)) => {}
        }
    })
    .await;
    Ok(())
}
