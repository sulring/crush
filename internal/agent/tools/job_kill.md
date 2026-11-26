Terminate a background shell process.

<usage>
- Provide the shell ID returned from a background bash execution
- Cancels the running process and cleans up resources
</usage>

<features>
- Stop long-running background processes
- Clean up completed background shells (removes them)
- Immediately terminates the process
</features>

<tips>
- Use this when you need to stop a background process
- The process is terminated immediately (similar to SIGTERM)
- A killed job sends no exit report; its final output stays readable with job_output
- Only jobs started in this session or by its subagents can be stopped
</tips>
