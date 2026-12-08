# Voice note → HubSpot

A Go (Gin) service that takes a field rep's voice note, turns it into structured CRM data with an LLM, and writes it to HubSpot as a note plus one follow-up task per next step.

```
audio ──► POST /voice-notes ──► transcribe ──► extract ──► validate ──► HubSpot
          (multipart)           gpt-transcribe  gpt-6-luna   Go rules     note + tasks
                                                strict JSON
                                                schema
```

## Quick start

You need Go 1.27+ (or Docker) and an OpenAI API key. A HubSpot account is optional.

```bash
cp .env.example .env      # then put your OPENAI_API_KEY in .env
make run                  # or: make docker
```

In another terminal, send the German sample note:

```bash
curl -s -F audio=@samples/de_baeckerei_huber.m4a http://localhost:8080/voice-notes
```

Without `HUBSPOT_TOKEN` the service runs in **dry-run mode**: the full pipeline runs and the response includes the exact HubSpot requests it would have sent. To write for real, create a HubSpot service key (**Development → Keys → Service keys → Create service key**; new private apps can no longer be created). Give it the scopes `crm.objects.contacts.read` and `crm.objects.contacts.write`, plus any notes or tasks scopes the picker offers. Put the key in `.env` as `HUBSPOT_TOKEN`, and pass the ID of a contact to attach to (the number in the contact's URL in HubSpot):

```bash
curl -s -F audio=@samples/en_northwind_service.m4a -F contact_id=12345 http://localhost:8080/voice-notes
```

## API

`POST /voice-notes`, multipart form data:

| Field         | Required | Description |
|---------------|----------|-------------|
| `audio`       | yes      | flac, m4a, mp3, mp4, mpeg, mpga, ogg, wav or webm; up to 25 MB |
| `contact_id`  | no       | HubSpot contact the note and tasks are associated with |
| `recorded_at` | no       | RFC 3339 time of recording, default now. Relative dates ("next Friday") resolve against it, so a phone uploading later should send it. |

`201 Created` returns the transcript, the extraction, token usage and the CRM result:

```json
{
  "transcript": "Kurze Notiz zum Termin eben bei der Bäckerei Huber …",
  "note": {
    "language": "de",
    "summary": "Frau Huber (Inhaberin, Bäckerei Huber) will den alten Etagenofen ersetzen …",
    "customer": { "contact_name": "Frau Huber", "company": "Bäckerei Huber" },
    "sentiment": "positive",
    "key_points": ["Budget ca. 40.000 €", "Vergleicht mit einem Wettbewerber"],
    "next_steps": [
      { "title": "Angebot für neuen Ofen schicken", "due_date": "2026-12-11", "priority": "HIGH" },
      { "title": "Frau Huber anrufen", "due_date": "2026-12-15", "priority": "MEDIUM" }
    ]
  },
  "usage": { "input_tokens": 812, "output_tokens": 164 },
  "crm": { "mode": "live", "note_id": "8123…", "task_ids": ["9123…", "9124…"] }
}
```

(Illustrative: actual wording varies by run.)

Errors name the stage that failed (`contact_check`, `transcribe`, `extract`, `validate`, `crm_sync`): `400` when `contact_id` does not exist in HubSpot (checked first, so nothing is transcribed or written), `422` when the extraction breaks a validation rule, `502` when OpenAI or HubSpot fails, `504` on timeout. Whatever was produced before the failure is returned too, so a failed CRM sync never loses the transcript.

`GET /healthz` reports whether the service is in `live` or `dry_run` mode.

## Making the LLM output verifiable

LLM output is treated as untrusted input until checked:

1. **Strict schema.** Extraction uses OpenAI Structured Outputs with a strict JSON schema ([internal/notes/notes.go](internal/notes/notes.go)), so the response always parses. A unit test checks the schema stays strict-compatible.
2. **Business rules in Go.** `Validate` rejects what a schema can't express: bad language codes, due dates before the recording, empty titles. Nothing reaches HubSpot otherwise.
3. **No invented facts.** The prompt forbids guessing names or dates; unnamed customers come back as `null`. One eval case checks exactly that.
4. **Measured, not eyeballed.** `make eval` runs the extraction prompt against golden transcripts in [eval/cases](eval/cases) and scores every field: language, sentiment, contact, company, number of next steps, each step's due date and priority, and whether key facts reach the summary. It prints per-check pass rates and token counts, and fails below a threshold so it can gate prompt or model changes in CI.

```bash
make eval                     # default model
make eval MODEL=gpt-6.2-sol   # compare another model on the same cases
```

Adding a case is one JSON file; `go test` checks every case parses with no unknown fields, so a typo can't silently skip a check.

## Project layout

```
cmd/server        HTTP service entry point
cmd/eval          eval runner and scorer
internal/api      Gin handler: upload checks, status codes
internal/pipeline transcribe → extract → validate → sync, behind small interfaces
internal/notes    VoiceNote type, JSON schema, prompt, validation
internal/openai   transcription + Responses API client (plain net/http)
internal/hubspot  note/task mapping, live and dry-run sync
eval/cases        golden transcripts with expected fields
samples           two generated voice notes (German, English)
```

`make test` runs vet and the unit tests offline: OpenAI and HubSpot are replaced by `httptest` servers and fakes.

## Configuration

| Variable                  | Default          |
|---------------------------|------------------|
| `OPENAI_API_KEY`          | required         |
| `OPENAI_TRANSCRIBE_MODEL` | `gpt-transcribe` |
| `OPENAI_EXTRACT_MODEL`    | `gpt-6-luna`     |
| `HUBSPOT_TOKEN`           | empty = dry run  |
| `PORT`                    | `8080`           |

