import asyncio
import os
import sys
from browser_use import Agent, ChatOpenAI
from dotenv import load_dotenv

load_dotenv()

async def main():
    prompt = sys.argv[1] if len(sys.argv) > 1 else "Find the number of stars of the browser-use repo"
    
    api_key = os.getenv("OPENROUTER_API_KEY") or os.getenv("DEEPSEEK_API_KEY") or os.getenv("OPENAI_API_KEY")
    base_url = os.getenv("OPENAI_API_BASE") or os.getenv("DEEPSEEK_BASE_URL")
    model = os.getenv("BROWSER_USE_MODEL")

    if os.getenv("OPENROUTER_API_KEY") and not base_url:
        base_url = "https://openrouter.ai/api/v1"
        model = model or "openai/gpt-4o"
    elif os.getenv("DEEPSEEK_API_KEY") and not base_url:
        base_url = "https://api.deepseek.com"
        model = model or "deepseek-chat"
    else:
        model = model or "gpt-4o"
    kwargs = {"model": model}
    if api_key:
        kwargs["api_key"] = api_key
    if base_url:
        kwargs["base_url"] = base_url

    llm = ChatOpenAI(**kwargs)
    agent = Agent(
        task=prompt,
        llm=llm,
    )
    result = await agent.run()
    if hasattr(result, 'final_result'):
        print(result.final_result())
    else:
        print(str(result))

if __name__ == "__main__":
    asyncio.run(main())
