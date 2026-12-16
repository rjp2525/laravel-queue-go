<?php

namespace App\Jobs;

use App\Support\Recorder;
use Illuminate\Contracts\Queue\ShouldBeEncrypted;
use Illuminate\Contracts\Queue\ShouldQueue;
use Illuminate\Foundation\Queue\Queueable;

class EncryptedJob implements ShouldQueue, ShouldBeEncrypted
{
    use Queueable;

    public function __construct(public string $secret) {}

    public function handle(): void
    {
        Recorder::record('encrypted', ['secret' => $this->secret]);
    }
}
