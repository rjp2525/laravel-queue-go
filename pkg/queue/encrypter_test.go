package queue

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var ciphers = []string{"aes-128-cbc", "aes-256-cbc", "aes-128-gcm", "aes-256-gcm"}

// encryptedFixtures were written by Laravel's Encrypter as
// encrypt(serialize(new SendInvoice)), the way Queue::createObjectPayload does.
func encryptedFixtures(t *testing.T) map[string]struct{ Key, Command string } {
	t.Helper()
	data, err := os.ReadFile("../../testdata/fixtures/encrypted_commands.json")
	require.NoError(t, err)
	var fixtures map[string]struct{ Key, Command string }
	require.NoError(t, json.Unmarshal(data, &fixtures))
	return fixtures
}

func encryptedRaw(command string) *RawJob {
	body, _ := json.Marshal(map[string]any{
		"uuid": "u", "displayName": `App\Jobs\SendInvoice`, "job": LaravelCallQueuedHandler,
		"data": map[string]any{"commandName": `App\Jobs\SendInvoice`, "command": command},
	})
	return &RawJob{Body: string(body), Queue: "default"}
}

func TestParseJobDecryptsLaravelFixtures(t *testing.T) {
	for cipher, f := range encryptedFixtures(t) {
		t.Run(cipher, func(t *testing.T) {
			enc, err := NewEncrypter(f.Key, strings.ToUpper(cipher))
			require.NoError(t, err)

			job, err := parseJob(context.Background(), encryptedRaw(f.Command), nil, enc)
			require.NoError(t, err)
			assert.Equal(t, FormatPHP, job.Format())
			assert.Equal(t, int64(42), job.GetInt("invoiceId"))
			assert.Equal(t, "ada@example.com", job.GetString("email"))
			assert.Equal(t, "café/ünïcode", job.GetString("note"))
		})
	}
}

func TestParseJobTriesPreviousKeys(t *testing.T) {
	f := encryptedFixtures(t)["aes-256-cbc"]
	current := "base64:" + base64.StdEncoding.EncodeToString(make([]byte, 32))

	enc, err := NewEncrypter(current, "aes-256-cbc", f.Key)
	require.NoError(t, err)
	job, err := parseJob(context.Background(), encryptedRaw(f.Command), nil, enc)
	require.NoError(t, err)
	assert.Equal(t, int64(42), job.GetInt("invoiceId"))

	wrong, err := NewEncrypter(current, "aes-256-cbc")
	require.NoError(t, err)
	_, err = parseJob(context.Background(), encryptedRaw(f.Command), nil, wrong)
	assert.ErrorContains(t, err, "MAC is invalid")
}

func TestDecryptRejectsTamperedPayloads(t *testing.T) {
	for cipher, f := range encryptedFixtures(t) {
		enc, err := NewEncrypter(f.Key, cipher)
		require.NoError(t, err)

		raw, err := base64.StdEncoding.DecodeString(f.Command)
		require.NoError(t, err)
		var p map[string]string
		require.NoError(t, json.Unmarshal(raw, &p))
		value := []byte(p["value"])
		value[2] ^= 1
		p["value"] = string(value)
		tampered, _ := json.Marshal(p)

		_, err = enc.decryptCommand(base64.StdEncoding.EncodeToString(tampered))
		assert.Error(t, err, cipher)
		_, err = enc.decryptCommand("not a payload")
		assert.Error(t, err, cipher)
	}
}

func TestNewEncrypterValidatesKeyAndCipher(t *testing.T) {
	_, err := NewEncrypter("0123456789abcdef", "aes-256-cbc")
	assert.Error(t, err)
	_, err = NewEncrypter("0123456789abcdef", "aes-128-ctr")
	assert.Error(t, err)
	_, err = NewEncrypter("0123456789abcdef", "AES-128-CBC")
	assert.NoError(t, err)
}

func TestEncryptedDispatchRoundTrip(t *testing.T) {
	for _, cipher := range ciphers {
		t.Run(cipher, func(t *testing.T) {
			enc, err := NewEncrypter(strings.Repeat("k", keySize(cipher)), cipher)
			require.NoError(t, err)
			driver := &chainCaptureDriver{}
			d := NewDispatcher(driver, WithEncrypter(enc))
			require.NoError(t, d.DispatchWithOptions(context.Background(), DispatchOptions{
				Job:   `App\Jobs\SendInvoice`,
				Args:  map[string]any{"invoiceId": 42},
				Chain: []ChainedJob{{Job: `App\Jobs\Notify`}},
			}))

			var p LaravelPayload
			require.NoError(t, json.Unmarshal(driver.pushed, &p))
			assert.NotContains(t, p.Data.Command, "invoiceId")

			job, err := parseJob(context.Background(), &RawJob{Body: string(driver.pushed)}, nil, enc)
			require.NoError(t, err)
			assert.Equal(t, int64(42), job.GetInt("invoiceId"))
			assert.Len(t, job.ChainedJobs(), 1)
		})
	}
}

func keySize(cipher string) int {
	if strings.Contains(cipher, "128") {
		return 16
	}
	return 32
}

// TestEncryptedCommandIsReadableByPHP decrypts a Go command with the steps of
// Illuminate\Encryption\Encrypter::decrypt and unserializes it like
// CallQueuedHandler::getCommand.
func TestEncryptedCommandIsReadableByPHP(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not installed")
	}
	script := filepath.Join(t.TempDir(), "decrypt.php")
	require.NoError(t, os.WriteFile(script, []byte(`<?php
namespace App\Jobs;
class SendInvoice { public $invoiceId; }
[, $key, $cipher, $payload] = $argv;
$p = json_decode(base64_decode($payload), true);
$iv = base64_decode($p['iv'], true);
$aead = str_ends_with($cipher, 'gcm');
if (! $aead && ! hash_equals(hash_hmac('sha256', $p['iv'].$p['value'], $key), $p['mac'])) exit("bad mac");
$plain = openssl_decrypt($p['value'], $cipher, $key, 0, $iv, $aead ? base64_decode($p['tag']) : '');
if ($plain === false) exit("decrypt failed");
echo get_class(unserialize(unserialize($plain))), ':', unserialize(unserialize($plain))->invoiceId;
`), 0o600))

	for _, cipher := range ciphers {
		key := strings.Repeat("x", keySize(cipher))
		enc, err := NewEncrypter(key, cipher)
		require.NoError(t, err)
		command, err := enc.encryptCommand(`O:20:"App\Jobs\SendInvoice":1:{s:9:"invoiceId";i:42;}`)
		require.NoError(t, err)

		out, err := exec.Command(php, script, key, cipher, command).CombinedOutput()
		require.NoError(t, err, string(out))
		assert.Equal(t, `App\Jobs\SendInvoice:42`, string(out), cipher)
	}
}
