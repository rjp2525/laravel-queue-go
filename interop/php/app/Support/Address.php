<?php

namespace App\Support;

class Address
{
    protected string $country = 'CA';

    private array $lines = [];

    public function __construct(public string $city, array $lines = [])
    {
        $this->lines = $lines;
    }

    public function toArray(): array
    {
        return ['city' => $this->city, 'country' => $this->country, 'lines' => $this->lines];
    }
}
