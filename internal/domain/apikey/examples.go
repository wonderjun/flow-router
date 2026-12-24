package apikey

import (
	"fmt"
)

// 调用示例协议与语言（OpenAI / Anthropic × curl / Python / TS / JS）。
type Protocol string

const (
	ProtocolOpenAI    Protocol = "openai"
	ProtocolAnthropic Protocol = "anthropic"
)

// ExampleSet 一组按语言划分的调用示例代码。
type ExampleSet struct {
	Curl       string
	Python     string
	TypeScript string
	JavaScript string
}

// DefaultAPIBase 是真实 API Key 视图缺省使用的网关地址。
const DefaultAPIBase = "https://api.wangjun.fun"

// BuildExamplesAtBase 按给定网关地址构建示例。
func BuildExamplesAtBase(p Protocol, key, apiBase string) ExampleSet {
	if p == ProtocolAnthropic {
		return buildAnthropicExamples(key, apiBase)
	}
	return buildOpenAIExamples(key, apiBase)
}

func buildOpenAIExamples(key, apiBase string) ExampleSet {
	const (
		path   = "/v1/chat/completions"
		model  = "gpt-4o"
		bodyTS = `{
    "model": "gpt-4o",
    "messages": [
        {"role": "user", "content": "Hello, how are you?"}
    ],
    "temperature": 0.7
}`
		bodyCurl = `{
    "model": "gpt-4o",
    "messages": [
      {
        "role": "user",
        "content": "Hello, how are you?"
      }
    ],
    "temperature": 0.7
  }`
	)
	return ExampleSet{
		Curl: fmt.Sprintf(`curl %[1]s%[2]s \
  -H "Authorization: Bearer %[3]s" \
  -H "Content-Type: application/json" \
  -d '%[4]s'`, apiBase, path, key, bodyCurl),
		Python: fmt.Sprintf(`import requests

url = "%[1]s%[2]s"
headers = {
    "Authorization": "Bearer %[3]s",
    "Content-Type": "application/json"
}
data = %[4]s

response = requests.post(url, headers=headers, json=data)
print(response.json())`, apiBase, path, key, bodyTS),
		TypeScript: fmt.Sprintf(`const url = '%[1]s%[2]s';
const headers = {
  Authorization: 'Bearer %[3]s',
  'Content-Type': 'application/json'
};
const data = {
  model: 'gpt-4o',
  messages: [
    { role: 'user', content: 'Hello, how are you?' }
  ],
  temperature: 0.7
};

const response = await fetch(url, {
  method: 'POST',
  headers,
  body: JSON.stringify(data)
});

console.log(await response.json());`, apiBase, path, key),
		JavaScript: fmt.Sprintf(`const url = '%[1]s%[2]s';
const headers = {
  Authorization: 'Bearer %[3]s',
  'Content-Type': 'application/json'
};
const data = {
  model: 'gpt-4o',
  messages: [
    { role: 'user', content: 'Hello, how are you?' }
  ],
  temperature: 0.7
};

fetch(url, {
  method: 'POST',
  headers,
  body: JSON.stringify(data)
})
  .then((response) => response.json())
  .then(console.log)
  .catch(console.error);`, apiBase, path, key),
	}
}

func buildAnthropicExamples(key, apiBase string) ExampleSet {
	const (
		path   = "/v1/messages"
		model  = "claude-haiku-4-5"
		bodyTS = `{
    "model": "claude-haiku-4-5",
    "max_tokens": 1024,
    "messages": [
        {"role": "user", "content": "Hello, how are you?"}
    ]
}`
		bodyCurl = `{
    "model": "claude-haiku-4-5",
    "max_tokens": 1024,
    "messages": [
      {
        "role": "user",
        "content": "Hello, how are you?"
      }
    ]
  }`
	)
	return ExampleSet{
		Curl: fmt.Sprintf(`curl %[1]s%[2]s \
  -H "x-api-key: %[3]s" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '%[4]s'`, apiBase, path, key, bodyCurl),
		Python: fmt.Sprintf(`import requests

url = "%[1]s%[2]s"
headers = {
    "x-api-key": "%[3]s",
    "anthropic-version": "2023-06-01",
    "Content-Type": "application/json"
}
data = %[4]s

response = requests.post(url, headers=headers, json=data)
print(response.json())`, apiBase, path, key, bodyTS),
		TypeScript: fmt.Sprintf(`const url = '%[1]s%[2]s';
const headers = {
  'x-api-key': '%[3]s',
  'anthropic-version': '2023-06-01',
  'Content-Type': 'application/json'
};
const data = {
  model: 'claude-haiku-4-5',
  max_tokens: 1024,
  messages: [
    { role: 'user', content: 'Hello, how are you?' }
  ]
};

const response = await fetch(url, {
  method: 'POST',
  headers,
  body: JSON.stringify(data)
});

console.log(await response.json());`, apiBase, path, key),
		JavaScript: fmt.Sprintf(`const url = '%[1]s%[2]s';
const headers = {
  'x-api-key': '%[3]s',
  'anthropic-version': '2023-06-01',
  'Content-Type': 'application/json'
};
const data = {
  model: 'claude-haiku-4-5',
  max_tokens: 1024,
  messages: [
    { role: 'user', content: 'Hello, how are you?' }
  ]
};

fetch(url, {
  method: 'POST',
  headers,
  body: JSON.stringify(data)
})
  .then((response) => response.json())
  .then(console.log)
  .catch(console.error);`, apiBase, path, key),
	}
}
