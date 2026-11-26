package playout

@Configuration
class RabbitConfig {
    static final String QUEUE = 'playout.schedule'

    @Bean
    Queue scheduleQueue() {
        new Queue(QUEUE, true)
    }

    @Bean
    TopicExchange playoutExchange() {
        new TopicExchange('playout.events')
    }

    @Bean
    Binding scheduleBinding(Queue scheduleQueue, TopicExchange playoutExchange) {
        BindingBuilder.bind(scheduleQueue).to(playoutExchange).with('schedule.*')
    }
}
