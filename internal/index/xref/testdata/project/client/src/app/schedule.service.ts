import { HttpClient } from '@angular/common/http';
import { environment } from '../environments/environment';

export interface Schedule {
  id: number;
  title: string;
  startsAt?: string;
  slots: Slot[];
}

@Injectable({ providedIn: 'root' })
export class ScheduleService {
  private readonly base = `${environment.apiUrl}/v1/schedules`;

  constructor(private http: HttpClient) {}

  load(id: number): Observable<Schedule> {
    return this.http.get<Schedule>(`${this.base}/${id}`);
  }

  create(s: Schedule) {
    return this.http.post<Schedule>(this.base, s);
  }

  publish(id: number) {
    return this.http.put(`${this.base}/${id}/publish`, {});
  }

  legacy() {
    return this.http.get(environment.apiUrl + '/v0/old');
  }
}
