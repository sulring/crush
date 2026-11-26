Finds both ends of the connections between services and modules in the working directory: HTTP endpoints and the code calling them, message publishers, bindings and listeners (RabbitMQ, Kafka, Spring Cloud Stream), and custom connections the user configured. Values built from constants, configuration properties (application.yml), environment files and beans are resolved across files.

<when_to_use>
- Who calls this endpoint? Which endpoint does this client call?
- Who consumes this message or queue? Where does this publisher's message go?
- What breaks if this DTO, message class, route, queue or routing key changes?
- Checking for calls to endpoints that do not exist, messages nobody consumes, and copies of a message or DTO class that disagree (check: true).
</when_to_use>

<usage>
- query: a route ("GET /api/schedules/{id}", "/schedules"), a queue, exchange, routing key or topic name, a class or handler name (payload, DTO, controller method), or a file or file:line to see what that code connects to.
- kind narrows to http, amqp, kafka, stream or a custom kind.
- check: true lists problems across the project instead: calls with no matching endpoint, publishers reaching no queue, payload drift between the copies of a class on each side.
- Each flow lists its members with file:line and the code they are in. "approximate" marks values that could not be fully resolved (a base URL or name only known at runtime); confirm those by reading the code.
- Matching is by name and path, not by running the code: treat results as strong leads and verify before large changes.
</usage>
