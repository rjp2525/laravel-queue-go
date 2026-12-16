<?php

namespace App\Support;

use App\Enums\Size;
use App\Enums\Status;
use App\Jobs\EncryptedJob;
use App\Jobs\FlakyJob;
use App\Jobs\ModelJob;
use App\Jobs\NestedJob;
use App\Jobs\ObjectJob;
use App\Jobs\SimpleJob;
use App\Models\User;
use Illuminate\Support\Facades\Bus;

class Fixtures
{
    public static function nested(): array
    {
        return [
            'name' => 'Zoë 😀',
            'nul' => "a\0b",
            'ints' => [1, -2, PHP_INT_MAX, PHP_INT_MIN],
            'floats' => [0.1, 1.0E+25, -0.0, 1.0E-5, 3.0, 0.0001, 1.0E+17, 123.456],
            'bools' => [true, false],
            'null' => null,
            5 => 'int key',
            '10' => 'numeric string key',
            '007' => 'zero-padded string key',
            'deep' => ['a' => ['b' => ['c' => [1, 2, 3]]]],
            'empty' => [],
            'sparse' => [3 => 'x', 1 => 'y'],
        ];
    }

    public static function dispatch(string $queue): void
    {
        SimpleJob::dispatch('hello', 42)->onQueue($queue);
        SimpleJob::dispatch('delayed', 7, false)->onQueue($queue)->delay(2);
        NestedJob::dispatch(self::nested())->onQueue($queue);
        ObjectJob::dispatch(new Address('Montréal', ['1 Rue', 'Apt 2']), Status::Archived, Size::Large, 2.5)->onQueue($queue);
        ModelJob::dispatch(User::find(1), User::whereIn('id', [2, 3])->get())->onQueue($queue);
        EncryptedJob::dispatch('s3cr3t ✓')->onQueue($queue);
        FlakyJob::dispatch('flaky-1')->onQueue($queue);
        Bus::chain([new SimpleJob('chain-1', 1), new SimpleJob('chain-2', 2)])->onQueue($queue)->dispatch();
    }
}
