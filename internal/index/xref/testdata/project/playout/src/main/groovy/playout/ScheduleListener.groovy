package playout

@Component
class ScheduleListener {

    @RabbitListener(queues = RabbitConfig.QUEUE)
    void onUpdate(ScheduleUpdated msg, @Header('x-id') String id) {
        println msg
    }

    @RabbitListener(bindings = @QueueBinding(
        value = @Queue(value = 'playout.ping', durable = 'true'),
        exchange = @Exchange(value = 'amq.direct', type = ExchangeTypes.DIRECT),
        key = 'ping'))
    void onPing(Ping ping) {}
}
