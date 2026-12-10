<?php

namespace App\Support;

use Illuminate\Support\Facades\Redis;

class Recorder
{
    public static function record(string $job, array $data): void
    {
        Redis::rpush('interop:results', json_encode(['job' => $job, 'data' => $data], JSON_PRESERVE_ZERO_FRACTION));
    }
}
