# Changes

Each version says what it was tried on: a car with its IHU version, or the simulator only.

## 0.2.0-beta

- **Talk**: speak a question through the car's microphone; the answer is shown and read aloud through the car's speakers. It needs a sensusLLM server with voice (`POST /v1/voice`, `GEMINI_API_KEY`). Simulator only (with a stand-in microphone in `tests/mic-sim.py`): the car's microphone and speakers have not been tried by this app.

## 0.1.1-beta

- Ran in a car (IHU 3.2): the questions work, reported by the maintainer.

- The store's summary and the empty screen say first that the app needs your own sensusLLM server and a token on a USB stick: it does nothing without them. Simulator only.

## 0.1.0-beta

- The first version: settings from a USB stick (taken only after a yes), a step-by-step test of the way to the server with a report, and fixed questions to the agent. Simulator only.
