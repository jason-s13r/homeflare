// Workers AI model names Workers commonly use, with their tasks: suggestions
// for the names a provider's model can answer to.
export const cfModels: { name: string; task: string }[] = [
  ...[
    "@cf/meta/llama-3.1-8b-instruct",
    "@cf/meta/llama-3.1-8b-instruct-fast",
    "@cf/meta/llama-3.2-1b-instruct",
    "@cf/meta/llama-3.2-3b-instruct",
    "@cf/meta/llama-3.2-11b-vision-instruct",
    "@cf/meta/llama-3.3-70b-instruct-fp8-fast",
    "@cf/meta/llama-4-scout-17b-16e-instruct",
    "@cf/mistralai/mistral-small-3.1-24b-instruct",
    "@cf/google/gemma-3-12b-it",
    "@cf/qwen/qwen3-30b-a3b-fp8",
    "@cf/qwen/qwq-32b",
    "@cf/qwen/qwen2.5-coder-32b-instruct",
    "@cf/deepseek-ai/deepseek-r1-distill-qwen-32b",
    "@cf/openai/gpt-oss-20b",
    "@cf/openai/gpt-oss-120b",
  ].map((name) => ({ name, task: "text-generation" })),
  ...["@cf/baai/bge-small-en-v1.5", "@cf/baai/bge-base-en-v1.5", "@cf/baai/bge-large-en-v1.5", "@cf/baai/bge-m3", "@cf/google/embeddinggemma-300m"].map(
    (name) => ({ name, task: "text-embeddings" }),
  ),
  ...["@cf/black-forest-labs/flux-1-schnell", "@cf/stabilityai/stable-diffusion-xl-base-1.0", "@cf/bytedance/stable-diffusion-xl-lightning"].map(
    (name) => ({ name, task: "text-to-image" }),
  ),
  ...["@cf/openai/whisper", "@cf/openai/whisper-large-v3-turbo"].map((name) => ({ name, task: "speech-recognition" })),
];

export const cfTask = (name: string) => cfModels.find((m) => m.name === name)?.task;
