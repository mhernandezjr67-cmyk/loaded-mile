// Package pretend makes up an ambulance service with a known truth: how often calls come in each hour of the week and how long
// they take. All of it is invented.
package pretend

import (
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"loadedmile/staffing/cover"
	"loadedmile/staffing/load"
)

const Hours = cover.Hours

// City is the truth.
type City struct {
	Calls [Hours]float64 // emergencies in an hour, on average
	Rides [Hours]float64 // booked rides
	Mean  float64        // minutes that one takes
	Sigma float64        // how much that differs
	Zone  *time.Location
	r     *rand.Rand
}

// New makes a city of a size: about so many trips a week.
func New(seed uint64, trips float64, zone *time.Location) *City {
	r := rand.New(rand.NewPCG(seed, 77))
	c := &City{Mean: 55 + r.Float64()*25, Sigma: .25 + r.Float64()*.25, Zone: zone, r: r}
	peak, night, rides := 12+r.Float64()*6, .25+r.Float64()*.2, .3+r.Float64()*.4
	var calls, booked float64
	for h := range Hours {
		day, at := h/24, float64(h%24)
		away := math.Abs(at + .5 - peak)
		away = min(away, 24-away)
		c.Calls[h] = night + (1-night)*math.Exp(-away*away/40)
		if (day == 5 || day == 6) && at >= 20 || (day == 6 || day == 0) && at < 3 { // weekend nights
			c.Calls[h] += .35
		}
		if day >= 1 && day <= 6 && at >= 5 && at < 18 { // dialysis and appointments, few on Saturday
			c.Rides[h] = .5
			if at < 7 || at >= 10 && at < 12 || at >= 15 && at < 17 {
				c.Rides[h] = 1.2
			}
			if day == 6 {
				c.Rides[h] *= .5
			}
		}
		calls, booked = calls+c.Calls[h], booked+c.Rides[h]
	}
	for h := range Hours {
		c.Calls[h] *= trips * (1 - rides) / calls
		c.Rides[h] *= trips * rides / booked
	}
	return c
}

// Truth is the average number of busy ambulances in the middle of each hour: all calls so far that are not over yet.
func (c *City) Truth() []float64 {
	out := make([]float64, Hours)
	over := func(minutes float64) float64 { // the share that takes longer
		return .5 * math.Erfc((math.Log(minutes)-c.mu())/c.Sigma/math.Sqrt2)
	}
	const step = 5.0
	for h := range out {
		for at := step / 2; at < 60; at += step {
			for ago := step / 2; ago < 24*60; ago += step {
				k := ((h*60+int(math.Floor(at-ago)))%(Hours*60) + Hours*60) % (Hours * 60) / 60
				out[h] += (c.Calls[k] + c.Rides[k]) / 60 * step * over(ago) * step / 60
			}
		}
	}
	return out
}

func (c *City) mu() float64 { return math.Log(c.Mean) - c.Sigma*c.Sigma/2 }

// Work makes the trips of so many weeks.
func (c *City) Work(start time.Time, weeks int) (jobs []load.Job) {
	end := start.In(c.Zone).AddDate(0, 0, 7*weeks)
	for t := start; t.Before(end); t = t.Add(time.Hour) {
		h := load.HourOf(t, c.Zone)
		for i, rate := range []float64{c.Calls[h], c.Rides[h]} {
			for at := c.r.ExpFloat64() / rate; rate > 0 && at < 1; at += c.r.ExpFloat64() / rate {
				from := t.Add(time.Duration(at * float64(time.Hour))).Truncate(time.Second)
				long := math.Exp(c.mu() + c.Sigma*c.r.NormFloat64())
				jobs = append(jobs, load.Job{ID: fmt.Sprintf("TRP-%06d", len(jobs)+1), From: from, To: from.Add(time.Duration(long * float64(time.Minute))), Emergency: i == 0})
			}
		}
	}
	return
}
